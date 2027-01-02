package dnsregistry

import (
	"backend/internal/requestcontext"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

type nodeImpact struct {
	Registered  bool       `json:"registered"`
	Online      bool       `json:"online"`
	Healthy     bool       `json:"healthy"`
	Validation  string     `json:"validation"`
	Eligible    bool       `json:"eligible"`
	Alternative bool       `json:"alternative"`
	Exclusion   string     `json:"exclusion"`
	Enabled     bool       `json:"enabled"`
	Sessions    int        `json:"sessions"`
	Routes      int        `json:"routes"`
	Allocations int        `json:"allocations"`
	Changed     *time.Time `json:"changed"`
	Reason      string     `json:"reason"`
	Pending     bool       `json:"pending"`
}

func (h *Handler) NodeStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	actor, ok := requestcontext.UserID(ctx)
	if !ok {
		writeJSONError(w, 403, "administrator required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	kind, id := chi.URLParam(r, "type"), chi.URLParam(r, "id")
	if id == "" || len(id) > 128 || strings.ContainsAny(id, "/\\") || (kind != "dns" && kind != "edge" && kind != "proxy") {
		writeJSONError(w, 400, "invalid node")
		return
	}
	var in struct {
		Enabled    *bool  `json:"enabled"`
		Validation string `json:"validation"`
		Reason     string `json:"reason"`
	}
	if r.Method == http.MethodPut {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil || d.Decode(new(any)) != io.EOF || (in.Enabled == nil) == (in.Validation == "") || (in.Validation != "" && in.Validation != "passed" && in.Validation != "failed") || len([]rune(in.Reason)) > 500 {
			writeJSONError(w, 400, "invalid status")
			return
		}
		in.Reason = strings.TrimSpace(in.Reason)
		if in.Enabled != nil && *in.Enabled {
			in.Reason = ""
		}
	}
	fail := func() { writeJSONError(w, 503, "node status unavailable") }
	if h.db == nil {
		fail()
		return
	}
	opts := pgx.TxOptions{}
	if r.Method == http.MethodGet {
		opts.IsoLevel = pgx.RepeatableRead
		opts.AccessMode = pgx.ReadOnly
	}
	tx, err := h.db.BeginTx(ctx, opts)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	var out nodeImpact
	lock := ""
	if r.Method == http.MethodPut {
		if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(722311)"); err != nil {
			fail()
			return
		}
		if _, err = tx.Exec(ctx, "SELECT FROM network_allocation_revision WHERE singleton FOR UPDATE"); err != nil {
			fail()
			return
		}
		lock = " FOR UPDATE"
	}
	var seen time.Time
	var status = "online"
	if kind == "dns" {
		err = tx.QueryRow(ctx, "SELECT NOT disabled,validation,last_seen_at FROM network_dns_admin WHERE id=$1"+lock, id).Scan(&out.Enabled, &out.Validation, &seen)
	} else {
		err = tx.QueryRow(ctx, "SELECT NOT proxy_disabled,validation,last_seen_at,status FROM network_agent_health WHERE id=$1 AND (proxy_capacity IS NOT NULL)=$2"+lock, id, kind == "proxy").Scan(&out.Enabled, &out.Validation, &seen, &status)
	}
	if err == pgx.ErrNoRows {
		writeJSONError(w, 404, "node not found")
		return
	}
	if err != nil {
		fail()
		return
	}
	if kind != "dns" {
		err = tx.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM network_sessions WHERE agent_id=$1 AND state='online' AND last_report_at>now()-interval '2 minutes'),
 (SELECT count(*) FROM network_route_assignments a JOIN network_route_agent_ips i ON i.id=a.agent_ip_id WHERE i.agent_id=$1),
 (SELECT count(*) FROM network_allocations WHERE agent_id=$1)`, id).Scan(&out.Sessions, &out.Routes, &out.Allocations)
		if err != nil {
			fail()
			return
		}
	}
	out.Registered = true
	out.Online = agentOnline(status, seen, h.offlineAfter)
	if in.Validation != "" {
		if out.Enabled || (in.Validation == "passed" && !out.Online) {
			writeJSONError(w, 409, "disable before validation and verify a fresh heartbeat")
			return
		}
		q := "UPDATE network_agent_health SET validation=$2 WHERE id=$1"
		if kind == "dns" {
			q = "UPDATE network_dns_admin SET validation=$2 WHERE id=$1"
		}
		if _, err = tx.Exec(ctx, q, id, in.Validation); err != nil {
			fail()
			return
		}
		if _, err = tx.Exec(ctx, "INSERT INTO network_validation_events(kind,node_id,actor,result) VALUES($1,$2,$3,$4)", kind, id, actor, in.Validation); err != nil {
			fail()
			return
		}
		out.Validation = in.Validation
	}
	out.Healthy = out.Online && out.Validation != "failed"
	if in.Enabled != nil && *in.Enabled && !out.Enabled && (!out.Healthy || out.Validation == "pending") {
		writeJSONError(w, 409, "fresh heartbeat and successful validation required")
		return
	}
	changed := in.Enabled != nil && *in.Enabled != out.Enabled
	if changed {
		out.Enabled = *in.Enabled
		q := "UPDATE network_dns_admin SET disabled=$2 WHERE id=$1"
		if kind != "dns" {
			q = "UPDATE network_agent_health SET proxy_disabled=$2 WHERE id=$1"
		}
		if _, err = tx.Exec(ctx, q, id, !out.Enabled); err != nil {
			fail()
			return
		}
		if kind != "dns" {
			if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(722312)"); err != nil {
				fail()
				return
			}
			if _, err = tx.Exec(ctx, "UPDATE network_agent_health SET revision=nextval('network_agent_health_revision_seq') WHERE id=$1", id); err != nil {
				fail()
				return
			}
			if _, err = tx.Exec(ctx, "UPDATE network_allocation_revision SET revision=revision+1 WHERE singleton"); err != nil {
				fail()
				return
			}
			if out.Enabled {
				if _, err = tx.Exec(ctx, "DELETE FROM network_excluded_addresses WHERE agent_id=$1", id); err != nil {
					fail()
					return
				}
			}
			if !out.Enabled {
				for _, stmt := range []string{
					`INSERT INTO network_excluded_addresses(agent_id,address)
 SELECT $1,ip FROM (
 SELECT address ip FROM network_allocations WHERE agent_id=$1
 UNION SELECT address_ipv6 FROM network_allocations WHERE agent_id=$1
 UNION SELECT public_ip FROM network_route_agent_ips WHERE agent_id=$1
 UNION SELECT jsonb_array_elements_text(diagnostics->'advertised_ips')::inet FROM network_agent_health WHERE id=$1
 ) ips WHERE ip IS NOT NULL ON CONFLICT DO NOTHING`,
					"DELETE FROM network_allocations WHERE agent_id=$1",
					"DELETE FROM network_edge_affinity WHERE agent_id=$1",
					"UPDATE network_route_assignments a SET state='pending',generation=generation+1,updated_at=now() FROM network_route_agent_ips i WHERE a.agent_ip_id=i.id AND i.agent_id=$1 AND a.state<>'releasing'",
					`INSERT INTO network_proxy_recovery(entitlement_id,region,protocol)
 SELECT c.entitlement_id,h.region,c.proxy_protocol FROM proxy_credentials c JOIN network_agent_health h ON h.id=c.proxy_node_id
 WHERE h.id=$1 AND c.revoked_at IS NULL AND c.applied_at IS NOT NULL
 ON CONFLICT(entitlement_id) DO UPDATE SET region=excluded.region,protocol=excluded.protocol,queued_at=now()`,
					"UPDATE proxy_credentials SET revoked_at=clock_timestamp() WHERE proxy_node_id=$1 AND revoked_at IS NULL",
					"DELETE FROM proxy_tunnel_tickets WHERE node_id=$1",
				} {
					if _, err = tx.Exec(ctx, stmt, id); err != nil {
						fail()
						return
					}
				}
			}
		}
		_, err = tx.Exec(ctx, "INSERT INTO network_node_events(kind,node_id,disabled,actor,reason,sessions,routes,allocations) VALUES($1,$2,$3,$4,$5,$6,$7,$8)", kind, id, !out.Enabled, actor, in.Reason, out.Sessions, out.Routes, out.Allocations)
		if err != nil {
			fail()
			return
		}
	}
	err = tx.QueryRow(ctx, "SELECT changed_at,reason,applied_at IS NULL FROM network_node_events WHERE kind=$1 AND node_id=$2 ORDER BY seq DESC LIMIT 1", kind, id).Scan(&out.Changed, &out.Reason, &out.Pending)
	if err != nil && err != pgx.ErrNoRows {
		fail()
		return
	}

	if kind == "dns" {
		err = tx.QueryRow(ctx, `SELECT coalesce(bool_or(id=$1),false),coalesce(bool_or(id<>$1),false) FROM network_dns_admin
 WHERE NOT disabled AND network_node_synced('dns',id) AND last_seen_at>now()-$2*interval '1 second'`, id, h.offlineAfter.Seconds()).Scan(&out.Eligible, &out.Alternative)
		if err != nil {
			fail()
			return
		}
	} else {
		err = tx.QueryRow(ctx, `WITH candidates AS (
 SELECT h.id FROM network_agent_health h JOIN network_agent_health src ON src.id=$1
 WHERE h.region=src.region AND NOT h.proxy_disabled AND h.status='online'
 AND h.last_seen_at>now()-$2*interval '1 second'
 AND ((src.proxy_capacity IS NOT NULL AND EXISTS(SELECT FROM ready_proxy_ip_nodes n WHERE n.id=h.id)
 AND h.proxy_capacity>(SELECT count(*) FROM proxy_credentials c WHERE c.proxy_node_id=h.id AND c.revoked_at IS NULL))
 OR (src.proxy_capacity IS NULL AND h.proxy_capacity IS NULL AND network_node_synced('edge',h.id)
 AND EXISTS(SELECT FROM network_session_agent_credentials c WHERE c.agent_id=h.id AND c.enabled)
 AND ((src.sni_capacity>0 AND h.diagnostics @> '{"sni_enabled":true}' AND h.sni_capacity>(SELECT count(*) FROM network_allocations a WHERE a.agent_id=h.id AND a.type='sni'))
 OR (src.route_capacity>0 AND h.route_capacity>(SELECT count(*) FROM network_allocations a WHERE a.agent_id=h.id AND a.type='route')
 AND EXISTS(SELECT FROM network_route_agent_ips i WHERE i.agent_id=h.id AND i.enabled AND i.last_seen_at>now()-$2*interval '1 second'))))))
 SELECT EXISTS(SELECT FROM candidates WHERE id=$1),EXISTS(SELECT FROM candidates WHERE id<>$1)`, id, h.offlineAfter.Seconds()).Scan(&out.Eligible, &out.Alternative)
		if err != nil {
			fail()
			return
		}
	}
	if out.Pending {
		out.Eligible = false
	}
	if !out.Enabled {
		out.Eligible = false
		out.Exclusion = "disabled"
	} else if out.Pending {
		out.Exclusion = "sync_pending"
	} else if !out.Eligible {
		out.Exclusion = "not_ready_or_full"
	}
	if changed && !out.Enabled && !out.Alternative {
		_, err = tx.Exec(ctx, `INSERT INTO user_notifications(user_id,type,title,message)
 SELECT id,'system','Network capacity warning','No ready replacement found for '||$2::text||' '||$3::text||'. Check capacity and node readiness.'
 FROM users WHERE id=$1 `, actor, kind, id)
		if err != nil {
			fail()
			return
		}
	}
	if tx.Commit(ctx) != nil {
		fail()
		return
	}
	if changed {
		slog.InfoContext(ctx, "node administrative status changed", "kind", kind, "node_id", id, "actor", actor, "enabled", out.Enabled, "sessions", out.Sessions, "routes", out.Routes, "allocations", out.Allocations)
		if !out.Enabled && !out.Alternative {
			slog.WarnContext(ctx, "no eligible replacement", "kind", kind, "node_id", id, "actor", actor)
		}
		if !out.Enabled && kind == "proxy" {
			slog.InfoContext(ctx, "proxy authorizations revoked", "node_id", id, "actor", actor, "sessions", out.Sessions)
		}
	}
	code := 200
	if in.Enabled != nil && out.Pending {
		code = 202
	}
	writeJSON(w, code, out)
}

// LifecycleVersion is a pre-deploy guard against older databases and binaries.
func (h *Handler) LifecycleVersion(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		writeJSONError(w, 503, "registry unavailable")
		return
	}
	if _, err := h.db.Exec(r.Context(), "SELECT n.validation,h.proxy_disabled,h.validation FROM network_dns_admin n,network_agent_health h LIMIT 0"); err != nil {
		writeJSONError(w, 503, "migration required")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"version": 1, "schema": 153, "disabledByDefault": true})
}
