package networksessions

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"time"

	"backend/internal/requestcontext"
)

type UserStatus struct {
	OnlineSessions        int64      `json:"onlineSessions"`
	LastAdminDisconnectAt *time.Time `json:"lastAdminDisconnectAt"`
}

// UserStatusHandler exposes only aggregate presence and confirmed disconnect
// time for the authenticated account, never administrator command details.
func (r *Repository) UserStatusHandler(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	userID, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	status, err := r.userStatus(req.Context(), userID)
	if err != nil {
		http.Error(w, "could not load session status", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, status)
}

const activeSessionPredicate = `s.state='online'
  AND s.last_report_at >= now() - interval '45 seconds'
  AND ((s.mode='proxy' AND EXISTS (
   SELECT 1 FROM proxy_credentials c
   JOIN users u ON u.id=c.user_id
   JOIN user_subscriptions sub ON sub.user_id=u.id
   WHERE c.id=s.proxy_credential_id AND c.user_id=s.user_id AND sub.id=s.subscription_id
   AND c.revoked_at IS NULL AND u.account_status='active'
   AND (c.entitlement_id IS NOT NULL AND EXISTS (SELECT FROM active_proxy_ip_authorizations a WHERE a.id=c.id))
   AND sub.status='active' AND sub.starts_at<=now() AND sub.expires_at>now()
   AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
  )) OR (s.mode<>'proxy' AND EXISTS (
   SELECT 1 FROM network_entitlements e
   JOIN user_subscriptions sub ON sub.id=e.subscription_id AND sub.user_id=e.user_id
   WHERE e.user_id=s.user_id AND e.subscription_id=s.subscription_id
   AND e.client_ip=s.client_ip AND e.status='active' AND network_live(e.last_activity_at)
   AND sub.status='active' AND sub.starts_at<=now() AND sub.expires_at>now()
   AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
  )))`

func (r *Repository) userStatus(ctx context.Context, userID uuid.UUID) (UserStatus, error) {
	// Bound pool acquisition and query execution so a saturated database
	// cannot hold dashboard requests indefinitely.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var status UserStatus
	err := r.DB.QueryRow(ctx, `
 SELECT
 (SELECT count(*) FROM network_sessions s
  WHERE s.user_id=$1 AND `+activeSessionPredicate+`),
 (SELECT max(c.acknowledged_at) FROM network_disconnect_commands c
  JOIN network_sessions s ON s.id=c.network_session_id
  WHERE s.user_id=$1 AND c.state='succeeded' AND NOT c.requested_by_owner)
 `, userID).Scan(&status.OnlineSessions, &status.LastAdminDisconnectAt)
	return status, err
}

// UserStatusStream sends a bounded authenticated snapshot stream. Clients
// reconnect using fresh credentials; no token is accepted in the URL.
func (r *Repository) UserStatusStream(w http.ResponseWriter, req *http.Request) {
	userID, ok := requestcontext.UserID(req.Context())
	if !ok {
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	controller := http.NewResponseController(w)
	ctx, cancel := context.WithTimeout(req.Context(), 20*time.Second)
	defer cancel()
	status, err := r.userStatus(ctx, userID)
	if err != nil {
		http.Error(w, "could not load session status", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		payload, err := json.Marshal(status)
		if err != nil {
			return
		}
		if _, err = fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
			return
		}
		if err = controller.Flush(); err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			status, err = r.userStatus(ctx, userID)
			if err != nil {
				return
			}
		}
	}
}
