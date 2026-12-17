package support

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

func validStatus(s string) bool {
	switch s {
	case "new", "in_progress", "answered", "closed":
		return true
	}
	return false
}

// Both routes use the same contact_messages section middleware.
func (h *Handler) AdminContactMessages(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, ok := actor(w, r); !ok {
		return
	}
	values := r.URL.Query()
	q := strings.TrimSpace(values.Get("search"))
	if len(q) > 200 {
		fail(w, 400, "search too long")
		return
	}
	page, limit := 1, 20
	if v := values.Get("page"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 1000000 {
			fail(w, 400, "invalid page")
			return
		}
		page = n
	}
	if v := values.Get("limit"); v != "" {
		n, e := strconv.Atoi(v)
		if e != nil || n < 1 || n > 100 {
			fail(w, 400, "invalid limit")
			return
		}
		limit = n
	}
	filter := ` WHERE ($1::text='' OR c.name ILIKE '%'||$1||'%' OR c.email ILIKE '%'||$1||'%' OR c.subject ILIKE '%'||$1||'%' OR c.message ILIKE '%'||$1||'%')`
	if values.Get("period") == "day" {
		filter += " AND c.created_at>=now()-interval '24 hours'"
	}
	args := []any{q}
	switch status := values.Get("status"); status {
	case "":
	case "actionable":
		filter += " AND c.status IN ('new','in_progress')"
	default:
		if !validStatus(status) {
			fail(w, 400, "invalid status")
			return
		}
		filter += " AND c.status=$2"
		args = append(args, status)
	}
	// A single snapshot keeps totals and paginated results consistent during triage.
	sql := `WITH matching AS NOT MATERIALIZED (SELECT c.* FROM contact_messages c` + filter + `),
 page AS (SELECT * FROM matching ORDER BY created_at DESC,id DESC LIMIT $` + strconv.Itoa(len(args)+1) + ` OFFSET $` + strconv.Itoa(len(args)+2) + `)
 SELECT (SELECT count(*) FROM matching),coalesce(jsonb_agg(jsonb_build_object(
 'id',p.id,'name',p.name,'email',p.email,'subject',p.subject,'message',p.message,
 'createdAt',p.created_at,'status',p.status,'version',p.status_version,
 'changedBy',e.actor_id,'changedByName',u.full_name,'changedAt',e.changed_at)
 ORDER BY p.created_at DESC,p.id DESC),'[]') FROM page p
 LEFT JOIN contact_status_events e ON e.message_id=p.id AND e.version=p.status_version
 LEFT JOIN users u ON u.id=e.actor_id`
	var total int64
	var items json.RawMessage
	if err := h.DB.QueryRow(r.Context(), sql, append(args, limit, (page-1)*limit)...).Scan(&total, &items); err != nil {
		fail(w, 500, "could not load contact messages")
		return
	}
	respond(w, 200, map[string]any{"messages": items, "total": total, "page": page, "limit": limit})
}

func (h *Handler) ContactStatus(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	admin, ok := actor(w, r)
	if !ok {
		return
	}
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	var b struct {
		Status  string
		Version *int
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if err != nil || dec.Decode(&b) != nil || dec.Decode(&struct{}{}) != io.EOF || !validStatus(b.Status) || b.Version == nil || *b.Version < 0 {
		fail(w, 400, "invalid status update")
		return
	}
	ctx := r.Context()
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		fail(w, 503, "database unavailable")
		return
	}
	defer tx.Rollback(ctx)
	var prev string
	var version int
	err = tx.QueryRow(ctx, "SELECT status,status_version FROM contact_messages WHERE id=$1 FOR UPDATE", id).Scan(&prev, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, 404, "message not found")
		return
	}
	if err != nil {
		fail(w, 500, "could not read message")
		return
	}
	if *b.Version != version {
		fail(w, 409, "message changed, refresh before updating")
		return
	}
	if prev == b.Status {
		w.WriteHeader(204)
		return
	}
	var changed time.Time
	err = tx.QueryRow(ctx, `WITH updated AS (UPDATE contact_messages SET status=$2,status_version=status_version+1 WHERE id=$1 RETURNING id,status_version,status)
 INSERT INTO contact_status_events(message_id,version,status,previous_status,actor_id)
 SELECT id,status_version,status,$3,$4 FROM updated RETURNING changed_at`, id, b.Status, prev, admin).Scan(&changed)
	if err != nil || tx.Commit(ctx) != nil {
		fail(w, 500, "could not update message")
		return
	}
	respond(w, 200, map[string]any{"status": b.Status, "version": version + 1, "changedBy": admin, "changedAt": changed})
}
