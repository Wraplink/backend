package payments

import (
	"backend/internal/requestcontext"
	"encoding/json"
	"net/http"
	"slices"
	"time"
	_ "time/tzdata"
)

type operation struct{ permission, query string }

// Sources are fixed SQL, never request data. Each queue has one current notification.
var queues = map[string]operation{
	"tickets":  {PermissionSupport, "SELECT t.id,t.updated_at at_time, NOT EXISTS (SELECT 1 FROM support_messages m WHERE m.ticket_id=t.id AND m.sender_role='support') first_reply FROM support_tickets t WHERE t.status='open'"},
	"contacts": {PermissionContactMessages, "SELECT c.id,c.created_at at_time,coalesce(e.changed_at,c.created_at) revision FROM contact_messages c LEFT JOIN contact_status_events e ON e.message_id=c.id AND e.version=c.status_version WHERE c.status IN ('new','in_progress')"},
	"receipts": {"payment_review", "SELECT id,created_at at_time FROM card_transfer_receipts WHERE status='pending_review'"},
	"wallet":   {"payment_review", "SELECT id,created_at at_time FROM wallet_card_receipts WHERE status='pending_review'"},
	"failed":   {PermissionOrders, "SELECT subscription_id id,updated_at at_time FROM payments WHERE status='failed' AND subscription_id IS NOT NULL AND updated_at>=now()-interval '24 hours'"},
	"delivery": {PermissionEmailNotifications, "SELECT id,created_at at_time FROM email_notification_outbox WHERE status='failed'"},
	"agents":   {PermissionNetworkMonitor, "SELECT id,last_seen_at at_time FROM network_agent_health WHERE status<>'online' OR last_seen_at<=$1"},
	"mail":     {"mail_center", ""},
}

func reportDates(from, to string) ([]any, bool) {
	if from == "" && to == "" {
		return nil, true
	}
	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		return nil, false
	}
	a, e := time.ParseInLocation(time.DateOnly, from, loc)
	b, f := time.ParseInLocation(time.DateOnly, to, loc)
	if e != nil || f != nil || b.Before(a) || !b.Before(a.AddDate(0, 0, 366)) || a.Year() < 2000 || b.Year() > 9998 {
		return nil, false
	}
	return []any{a, b.AddDate(0, 0, 1)}, true
}

func (h *Handler) operationAccess(w http.ResponseWriter, r *http.Request) []string {
	w.Header().Set("Cache-Control", "private, no-store")
	p := h.effectivePermissions(w, r)
	if p != nil && len(p) == 0 {
		writeJSONError(w, 403, "administrator required")
	}
	return p
}

func (h *Handler) Operations(ttl func() time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		perms := h.operationAccess(w, r)
		if len(perms) == 0 {
			return
		}
		dates, ok := reportDates(r.URL.Query().Get("from"), r.URL.Query().Get("to"))
		if !ok {
			writeJSONError(w, 400, "invalid reporting period")
			return
		}
		actor, _ := requestcontext.UserID(r.Context())
		out := map[string]json.RawMessage{}
		load := func(key, sql string, args ...any) {
			var data json.RawMessage
			if err := h.service.repository.db.QueryRow(r.Context(), sql, args...).Scan(&data); err != nil {
				data = nil
			}
			out[key] = data
		}
		if r.URL.Query().Get("reportOnly") != "1" {
			allowed := []string{}
			for key, q := range queues {
				if slices.Contains(perms, q.permission) {
					allowed = append(allowed, key)
				}
			}
			load("reads", "SELECT coalesce(jsonb_object_agg(category,version),'{}') FROM admin_operation_reads WHERE user_id=$1 AND category=ANY($2)", actor, allowed)
			for key, q := range queues {
				if q.query == "" || !slices.Contains(perms, q.permission) {
					continue
				}
				var args []any
				if key == "agents" {
					if ttl() <= 0 {
						out[key] = nil
						continue
					}
					args = []any{time.Now().Add(-ttl())}
				}
				revision := "at_time"
				if key == "contacts" {
					revision = "revision"
				}
				extra := ""
				if key == "tickets" {
					extra = "'firstReply',count(*) FILTER(WHERE first_reply),"
				}
				load(key, `SELECT jsonb_build_object(`+extra+`'count',count(*),'oldest',min(at_time),'latest',max(at_time),
 'version',md5(coalesce(extract(epoch from max(`+revision+`))::text,'')||coalesce(max(id::text) FILTER(WHERE at_time IS NOT NULL),''))) FROM (`+q.query+`) q`, args...)
			}
		}
		if len(dates) > 0 {
			if sql := activitySQL(perms); sql != "" {
				load("activity", sql)
			}
			for key, q := range reports {
				if !slices.Contains(perms, q.permission) {
					continue
				}
				if key == "network" {
					if ttl() > 0 {
						load(key, q.query, time.Now().Add(-ttl()))
					} else {
						out[key] = nil
					}
					continue
				}
				load(key, q.query, dates...)
			}
		}
		writeJSON(w, 200, out)
	}
}

func (h *Handler) ReadOperations(w http.ResponseWriter, r *http.Request) {
	perms := h.operationAccess(w, r)
	if len(perms) == 0 {
		return
	}
	actor, _ := requestcontext.UserID(r.Context())
	var versions map[string]string
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&versions) != nil || len(versions) == 0 {
		writeJSONError(w, 400, "expected versions")
		return
	}
	for k, v := range versions {
		q, ok := queues[k]
		if !ok || !slices.Contains(perms, q.permission) {
			writeJSONError(w, 403, "not permitted")
			return
		}
		if len(v) == 0 || len(v) > 128 {
			writeJSONError(w, 400, "invalid version")
			return
		}
	}
	_, err := h.service.repository.db.Exec(r.Context(), `INSERT INTO admin_operation_reads(user_id,category,version)
 SELECT $1,key,value FROM jsonb_each_text($2::jsonb) ORDER BY key
 ON CONFLICT(user_id,category) DO UPDATE SET version=excluded.version,read_at=now()`, actor, versions)
	if err != nil {
		writeJSONError(w, 503, "read state unavailable")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
