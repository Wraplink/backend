package networksessions

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"backend/internal/requestcontext"
)

type activeSession struct {
	ID               uuid.UUID  `json:"id"`
	AgentID          string     `json:"agentId"`
	Region           string     `json:"region,omitempty"`
	Mode             string     `json:"mode"`
	Protocol         string     `json:"protocol"`
	ClientIP         string     `json:"clientIp"`
	ConnectedAt      time.Time  `json:"connectedAt"`
	LastHeartbeat    time.Time  `json:"lastHeartbeat"`
	LastActivityAt   time.Time  `json:"lastActivityAt"`
	LastReportAt     time.Time  `json:"lastReportAt"`
	NodeHeartbeat    time.Time  `json:"nodeHeartbeat"`
	Status           Status     `json:"status"`
	UploadBytes      int64      `json:"uploadBytes"`
	DownloadBytes    int64      `json:"downloadBytes"`
	CanDisconnect    bool       `json:"canDisconnect"`
	PendingCommandID *uuid.UUID `json:"pendingCommandId"`
}

const activeSessionLimit = 100

func (r *Repository) userSessions(ctx context.Context, owner uuid.UUID) ([]activeSession, error) {
	rows, err := r.DB.Query(ctx, `
		SELECT s.id, s.agent_id, a.region, s.mode, s.protocol, host(s.client_ip),
			s.connected_at, s.last_activity_at, s.last_report_at, a.last_seen_at, s.state, s.upload_bytes, s.download_bytes,
			(s.mode='proxy' OR (s.mode='sni' AND s.protocol='tcp')), c.id
		FROM network_sessions s
		JOIN network_agent_health a ON a.id=s.agent_id
		LEFT JOIN network_disconnect_commands c ON c.network_session_id=s.id AND c.state='pending'
			AND c.created_at >= now() - interval '2 minutes' AND c.requested_by_owner AND c.actor_user_id=$1
		WHERE s.user_id=$1 AND `+activeSessionPredicate+`
		ORDER BY s.connected_at DESC, s.id DESC LIMIT $2
	`, owner, activeSessionLimit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]activeSession, 0)
	for rows.Next() {
		var s activeSession
		if err := rows.Scan(&s.ID, &s.AgentID, &s.Region, &s.Mode, &s.Protocol, &s.ClientIP, &s.ConnectedAt,
			&s.LastActivityAt, &s.LastReportAt, &s.NodeHeartbeat, &s.Status, &s.UploadBytes, &s.DownloadBytes, &s.CanDisconnect, &s.PendingCommandID); err != nil {
			return nil, err
		}
		s.ConnectedAt = s.ConnectedAt.UTC()
		s.LastHeartbeat = s.LastReportAt.UTC() // Legacy field used by older dashboards.
		items = append(items, s)
	}
	return items, rows.Err()
}

func (r *Repository) UserSessionsHandler(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
	defer cancel()
	items, err := r.userSessions(ctx, owner)
	if err != nil {
		http.Error(w, "could not list active sessions", http.StatusInternalServerError)
		return
	}
	truncated := len(items) > activeSessionLimit
	if truncated {
		items = items[:activeSessionLimit]
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "truncated": truncated})
}

type userCommand struct {
	ID     uuid.UUID     `json:"commandId"`
	Status CommandStatus `json:"status"`
}

func (r *Repository) UserDisconnectHandler(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	id, idErr := uuid.Parse(chi.URLParam(req, "sessionID"))
	key, keyErr := uuid.Parse(req.Header.Get("Idempotency-Key"))
	if idErr != nil || keyErr != nil || id == uuid.Nil || key == uuid.Nil {
		http.Error(w, "a session ID and UUID idempotency key are required", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
	defer cancel()
	var owned bool
	err := r.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM network_sessions WHERE id=$1 AND user_id=$2)`, id, owner).Scan(&owned)
	if err != nil {
		http.Error(w, "could not verify session ownership", http.StatusInternalServerError)
		return
	}
	if !owned {
		http.NotFound(w, req)
		return
	}
	// The persistent command records the actor, target, reason and outcome.
	command, err := r.submitDisconnect(ctx, id, owner, "Account owner requested disconnect", "owner:"+key.String(), true)
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errDisconnectConflict), errors.As(err, &pgErr) && pgErr.Code == "23505":
		http.Error(w, "session unavailable or disconnect already pending", http.StatusConflict)
	case err != nil:
		http.Error(w, "could not submit disconnect", http.StatusInternalServerError)
	default:
		writeJSON(w, http.StatusAccepted, userCommand{command.ID, command.State})
	}
}

func (r *Repository) UserCommandHandler(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	id, err := uuid.Parse(chi.URLParam(req, "commandID"))
	if err != nil {
		http.Error(w, "invalid disconnect command ID", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), 2*time.Second)
	defer cancel()
	command := userCommand{ID: id}
	err = r.DB.QueryRow(ctx, `
		SELECT CASE WHEN c.state='pending' AND c.created_at < now() - interval '2 minutes'
			THEN 'expired' ELSE c.state END
		FROM network_disconnect_commands c JOIN network_sessions s ON s.id=c.network_session_id
		WHERE c.id=$1 AND c.actor_user_id=$2 AND s.user_id=$2 AND c.requested_by_owner
	`, id, owner).Scan(&command.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, req)
		return
	}
	if err != nil {
		http.Error(w, "could not load disconnect command", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, command)
}
