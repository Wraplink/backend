package dnsregistry

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"backend/internal/requestcontext"
	"github.com/jackc/pgx/v5"
)

// edgeSettingsVersionSQL fingerprints only the persisted settings, not runtime policy churn.
// PostgreSQL JSONB has a canonical key order; the token is an admin concurrency check, not authentication.
const edgeSettingsVersionSQL = "encode(sha256(convert_to(edge_settings::text, 'UTF8')), 'hex')"

type EdgeSettings struct {
	CNAME       bool `json:"cname_enabled,omitempty"`
	Depth       int  `json:"cname_depth,omitempty"`
	Lifetime    int  `json:"cname_ttl,omitempty"`
	Diagnostics bool `json:"cname_diagnostics,omitempty"`

	Enabled   bool     `json:"enabled"`
	Strategy  string   `json:"strategy"`
	Automatic bool     `json:"automatic"`
	Timeout   int      `json:"timeout"`
	Failures  int      `json:"failures"`
	Recovery  int      `json:"recovery"`
	Attempts  int      `json:"attempts"`
	Draining  []string `json:"draining"`
	Cooldown  int      `json:"cooldown"`
}

func (s EdgeSettings) valid() bool {
	if s.CNAME && (!s.Enabled || s.Strategy != "session" || s.Depth == 0 || s.Lifetime == 0) {
		return false
	}
	if s.Depth < 0 || s.Depth > 16 || s.Lifetime < 0 || s.Lifetime > 300 {
		return false
	}
	return slices.Contains([]string{"session", "client", "domain", "round_robin"}, s.Strategy) &&
		s.Timeout >= 5 && s.Timeout <= 300 && s.Cooldown >= 0 && s.Cooldown <= 3600 &&
		s.Failures >= 1 && s.Failures <= 10 && s.Recovery >= 1 && s.Recovery <= 10 &&
		s.Attempts >= 1 && s.Attempts <= 100 && len(s.Draining) <= 128
}

func decodeEdge(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	return d.Decode(v) == nil && d.Decode(new(any)) == io.EOF
}

func (h *Handler) PutEdgeSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision int64        `json:"revision"`
		Version  string       `json:"edge_settings_version,omitempty"`
		Settings EdgeSettings `json:"settings"`
	}
	s := &in.Settings
	if !decodeEdge(w, r, &in) || in.Revision < 1 || (in.Version != "" && len(in.Version) != 64) || !s.valid() {
		writeJSONError(w, 400, "invalid edge settings")
		return
	}
	for _, id := range s.Draining {
		if strings.TrimSpace(id) != id || id == "" || len(id) > 128 {
			writeJSONError(w, 400, "invalid draining agent")
			return
		}
	}
	if s.Enabled && !h.SharedAllocationsEnabled() {
		writeJSONError(w, 409, "shared allocations required")
		return
	}
	actor, ok := requestcontext.UserID(r.Context())
	if !ok {
		writeJSONError(w, 403, "missing administrator")
		return
	}
	var rev int64
	var version string
	var savedSettings EdgeSettings
	if h.db == nil {
		writeJSONError(w, 503, "database unavailable")
		return
	}
	err := h.db.QueryRow(r.Context(), `WITH saved AS (
 UPDATE network_domain_policy_revision SET edge_settings=$1,revision=revision+1,updated_at=now()
 WHERE singleton AND (CASE WHEN $4::text = '' THEN revision=$2 ELSE `+edgeSettingsVersionSQL+`=$4 END)
 RETURNING revision,edge_settings)
 INSERT INTO network_edge_settings_audit(revision,actor,settings)
 SELECT revision,$3,edge_settings FROM saved RETURNING revision,settings,encode(sha256(convert_to(settings::text, 'UTF8')), 'hex')`, s, in.Revision, actor, in.Version).Scan(&rev, &savedSettings, &version)
	if err == pgx.ErrNoRows {
		writeJSONError(w, 409, "reload settings")
		return
	}
	if err != nil {
		writeJSONError(w, 503, "settings unavailable")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, map[string]any{"revision": rev, "edge_settings": savedSettings, "edge_settings_version": version})
}

func (h *Handler) SelectEdge(w http.ResponseWriter, r *http.Request) {
	if h.controlKey == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Network-Control-Key")), []byte(h.controlKey)) != 1 {
		writeJSONError(w, 401, "invalid network control key")
		return
	}
	var in struct {
		Entitlement, IP, Mode, Domain, Name string
		Candidates                          []string
		Revision                            int64
		Probe                               bool
	}
	if !decodeEdge(w, r, &in) || len(in.Candidates) == 0 || len(in.Candidates) > 512 || len(in.Name) > 253 || in.Name == "" || len(in.Domain) > 253 || (in.Mode != "gaming" && in.Mode != "developer") {
		writeJSONError(w, 400, "invalid selection")
		return
	}
	unavailable := func(reason string) {
		// Only authenticated diagnostics emit details. Do not log user data,
		// credentials, domain names, or database error strings.
		if in.Probe {
			slog.Warn("edge selection probe unavailable", "reason", reason, "request_revision", in.Revision)
		}
		writeJSONError(w, 503, "no eligible edge")
	}
	if h.db == nil {
		unavailable("database_unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 1800*time.Millisecond)
	defer cancel()
	tx, err := h.db.Begin(ctx)
	if err != nil {
		unavailable("transaction_begin")
		return
	}
	defer tx.Rollback(ctx)
	// Serialize first use and failover against other controllers and revocation.
	var settings EdgeSettings
	var revisionMatches bool
	// Keep the unique grant as the driving lookup. With stale statistics a
	// flattened join can scan every subscription and recheck this grant for
	// each row. Scalar checks are keyed by this grant and NULL fails closed.
	err = tx.QueryRow(ctx, `SELECT p.edge_settings, p.revision=$1 FROM network_entitlements e
 CROSS JOIN network_domain_policy_revision p
 WHERE p.singleton AND e.id=$2 AND e.client_ip=$3::inet
 AND e.status='active' AND network_live(e.last_activity_at)
 AND (SELECT u.account_status='active' FROM users u WHERE u.id=e.user_id)
 AND (SELECT s.status='active' AND s.starts_at<=now() AND s.expires_at>now()
      AND (s.unlimited_bandwidth OR s.used_bytes<s.data_limit_bytes)
      FROM user_subscriptions s WHERE s.id=e.subscription_id)
 AND coalesce((SELECT m.mode FROM user_connection_modes m WHERE m.user_id=e.user_id),'gaming')=$4
 FOR UPDATE OF e`, in.Revision, in.Entitlement, in.IP, in.Mode).Scan(&settings, &revisionMatches)
	// Check the revision from the same snapshot before reading or writing
	// any binding. A settings fingerprint alone cannot authorize stale rules.
	if err == pgx.ErrNoRows {
		unavailable("ineligible_grant")
		return
	}
	if err != nil {
		unavailable("grant_lookup")
		return
	}
	if !revisionMatches {
		unavailable("stale_policy_revision")
		return
	}
	if !settings.Enabled {
		unavailable("affinity_disabled")
		return
	}
	scope := settings.Strategy + "/" + in.Mode
	if settings.Strategy == "domain" {
		scope += "/" + in.Name
	}
	if h.offlineAfter > 0 {
		settings.Timeout = min(settings.Timeout, max(1, int(h.offlineAfter/time.Second)))
	}
	var old string
	var switches int
	var cooling, live bool
	err = tx.QueryRow(ctx, `SELECT a.agent_id,a.switches, a.selected_at + $3 * interval '1 second'>now(),
 coalesce(NOT h.proxy_disabled AND network_node_synced('edge',h.id) AND h.status='online' AND h.sni_capacity>0 AND h.diagnostics @> '{"sni_enabled":true}'::jsonb AND h.last_seen_at>now()-$4 * interval '1 second',false)
 FROM network_edge_affinity a LEFT JOIN network_agent_health h ON h.id=a.agent_id
 WHERE a.entitlement_id=$1 AND a.scope=$2`, in.Entitlement, scope, settings.Cooldown, settings.Timeout*settings.Failures).Scan(&old, &switches, &cooling, &live)
	if err != nil && err != pgx.ErrNoRows {
		unavailable("binding_lookup")
		return
	}
	if old != "" && !live && (!settings.Automatic || switches >= settings.Attempts || (switches > 0 && cooling)) {
		unavailable("replacement_blocked")
		return
	}
	if old == "" && settings.Strategy == "domain" {
		// Bound user-controlled state even for unmatched Hijack All names.
		var full bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM network_edge_affinity WHERE entitlement_id=$1 OFFSET 4095)", in.Entitlement).Scan(&full); err != nil || full {
			unavailable("binding_limit")
			return
		}
	}
	if !live {
		in.Candidates = slices.DeleteFunc(in.Candidates, func(id string) bool { return slices.Contains(settings.Draining, id) })
		if len(in.Candidates) == 0 {
			unavailable("no_candidates")
			return
		}
	}
	seed := in.Entitlement
	if settings.Strategy == "client" {
		seed = in.IP
	}
	// A missing local lease is not evidence that a healthy node failed.
	// Never replace a live binding because of controller snapshot lag.
	if settings.Strategy == "round_robin" && !live && !in.Probe {
		var ticket int64
		if tx.QueryRow(ctx, "SELECT nextval('network_edge_rotation')").Scan(&ticket) != nil {
			unavailable("rotation")
			return
		}
		slices.Sort(in.Candidates)
		i := int((ticket - 1) % int64(len(in.Candidates)))
		in.Candidates = append(in.Candidates[i:], in.Candidates[:i]...)
	}
	var id string
	err = tx.QueryRow(ctx, `SELECT h.id FROM network_agent_health h
 WHERE h.id=ANY($1::text[]) AND NOT h.proxy_disabled AND network_node_synced('edge',h.id) AND h.status='online' AND h.sni_capacity>0 AND h.proxy_capacity IS NULL AND h.diagnostics @> '{"sni_enabled":true}'::jsonb
 AND h.last_seen_at>now()-$2 * interval '1 second'
 AND (CASE WHEN $3::text='' THEN h.diagnostics @> '{"gaming_dynamic_enabled":true,"sni_enabled":true}'::jsonb
 ELSE EXISTS(SELECT FROM network_allocations a WHERE a.agent_id=h.id AND a.domain=$3
 AND a.type='sni' AND a.state='active' AND a.expires_at>clock_timestamp()) END)
 AND ($4::boolean OR (SELECT count(*) FROM network_sessions s WHERE s.agent_id=h.id AND s.mode='sni' AND s.state='online' AND s.last_report_at>now()-$2*interval '1 second')<h.sni_capacity) AND (NOT $4::boolean OR h.id=$5) AND ($4 OR h.edge_heartbeats >= $8)
 ORDER BY CASE WHEN $6='round_robin' THEN array_position($1::text[],h.id) END, CASE WHEN $4 OR $6='client' THEN 0 ELSE
 greatest((SELECT count(*) FROM network_edge_affinity b WHERE b.agent_id=h.id),
 (SELECT count(*) FROM network_sessions s WHERE s.agent_id=h.id AND s.mode='sni'
 AND s.state='online' AND s.last_report_at > now()-$2 * interval '1 second'))::float8/h.sni_capacity END,
 md5($7::text||h.id) LIMIT 1 FOR SHARE OF h`, in.Candidates, settings.Timeout, in.Domain, live, old, settings.Strategy, seed+scope, settings.Recovery).Scan(&id)
	if err == pgx.ErrNoRows {
		unavailable("no_eligible_agent")
		return
	}
	if err != nil {
		unavailable("candidate_lookup")
		return
	}
	if id != old && !in.Probe {
		_, err = tx.Exec(ctx, `INSERT INTO network_edge_affinity(entitlement_id,scope,agent_id) VALUES($1,$2,$3)
 ON CONFLICT(entitlement_id,scope) DO UPDATE SET switches=network_edge_affinity.switches+1,agent_id=excluded.agent_id,selected_at=now()`, in.Entitlement, scope, id)
		if err != nil {
			unavailable("binding_write")
			return
		}
	}
	if tx.Commit(ctx) != nil {
		unavailable("commit")
		return
	}
	if !in.Probe && old != "" && id != old {
		slog.InfoContext(ctx, "edge session reassigned", "previous_node", old, "node_id", id)
	}
	writeJSON(w, 200, map[string]string{"agent": id})
}
