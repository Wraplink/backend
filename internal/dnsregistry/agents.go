package dnsregistry

import (
	"backend/internal/nodestatus"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

type AgentDiagnostics struct {
	AdvertisedIPs        []string `json:"advertised_ips,omitempty"`
	SNIEnabled           bool     `json:"sni_enabled"`
	GamingDynamicEnabled bool     `json:"gaming_dynamic_enabled"`
}

func (d AgentDiagnostics) valid() bool {
	if len(d.AdvertisedIPs) > 256 || (d.GamingDynamicEnabled && !d.SNIEnabled) {
		return false
	}
	for _, value := range d.AdvertisedIPs {
		ip, err := netip.ParseAddr(value)
		if err != nil || ip.Zone() != "" || !ip.IsGlobalUnicast() {
			return false
		}
	}
	return true
}

// AgentRegistration is the authenticated Backend heartbeat and registration contract.
type AgentRegistration struct {
	ID          string           `json:"agent_id"`
	Region      string           `json:"region"`
	Diagnostics AgentDiagnostics `json:"diagnostics"`
	Capacity    struct {
		SNI   int `json:"sni"`
		Route int `json:"route"`
	} `json:"capacity"`
}

func (h *Handler) agentAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if !h.Enabled() {
		writeJSONError(w, http.StatusNotFound, "not found")
		return false
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Network-Control-Key")), []byte(h.controlKey)) != 1 {
		writeJSONError(w, http.StatusUnauthorized, "invalid network control key")
		return false
	}
	if h.db == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "database unavailable")
		return false
	}
	return true
}

func (h *Handler) RegisterAgent(w http.ResponseWriter, r *http.Request) {
	if !h.agentAuthorized(w, r) {
		return
	}
	var req AgentRegistration
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeJSONError(w, 400, "invalid request")
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	if req.ID == "" || strings.HasPrefix(req.ID, "proxy-") || len(req.ID) > 128 || req.Capacity.SNI < 0 || req.Capacity.Route < 0 || req.Capacity.SNI+req.Capacity.Route == 0 || !req.Diagnostics.valid() || (req.Diagnostics.GamingDynamicEnabled && req.Capacity.SNI == 0) {
		writeJSONError(w, 400, "invalid agent identity or capacity")
		return
	}
	_, err := h.db.Exec(r.Context(), `INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,registered_at,last_seen_at,revision,diagnostics,proxy_disabled,validation)
 VALUES ($1,$2,$3,$4,'online',now(),now(),nextval('network_agent_health_revision_seq'),$5,true,'pending')
 ON CONFLICT (id) DO UPDATE SET region=EXCLUDED.region,sni_capacity=EXCLUDED.sni_capacity,route_capacity=EXCLUDED.route_capacity,
 status='online',last_seen_at=now(),diagnostics=EXCLUDED.diagnostics,revision=nextval('network_agent_health_revision_seq') WHERE network_agent_health.proxy_capacity IS NULL`, req.ID, req.Region, req.Capacity.SNI, req.Capacity.Route, req.Diagnostics)
	if err != nil {
		writeJSONError(w, 500, "agent registration failed")
		return
	}
	h.writeAgentState(w, r, req.ID)
}

func (h *Handler) HeartbeatAgent(w http.ResponseWriter, r *http.Request) {
	if !h.agentAuthorized(w, r) {
		return
	}
	var req struct {
		AgentID string `json:"agent_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, 400, "invalid request")
		return
	}
	tag, err := h.db.Exec(r.Context(), `UPDATE network_agent_health SET status='online',last_seen_at=now(),
 revision=nextval('network_agent_health_revision_seq') WHERE id=$1 AND proxy_capacity IS NULL`, strings.TrimSpace(req.AgentID))
	if err != nil {
		writeJSONError(w, 500, "heartbeat failed")
		return
	}
	if tag.RowsAffected() == 0 {
		writeJSONError(w, 404, "agent not registered")
		return
	}
	h.writeAgentState(w, r, strings.TrimSpace(req.AgentID))
}

// AgentSnapshot provides deterministic keyset pages. Revision changes force
// consumers to discard partial results and retry from the first page.
func (h *Handler) AgentSnapshot(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !h.agentAuthorized(w, r) {
		return
	}
	cursor := r.URL.Query().Get("cursor")
	if len(cursor) > 128 {
		writeJSONError(w, 400, "invalid cursor")
		return
	}
	tx, err := h.db.Begin(r.Context())
	if err != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err = tx.Exec(r.Context(), "SELECT pg_advisory_xact_lock_shared(722312)"); err != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	var revision int64
	err = tx.QueryRow(r.Context(), `SELECT last_value FROM network_agent_health_revision_seq`).Scan(&revision)
	if err != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	rows, err := tx.Query(r.Context(), `SELECT id,region,sni_capacity,route_capacity,status,registered_at,last_seen_at,diagnostics
 FROM network_agent_health WHERE id>$1 AND NOT proxy_disabled AND network_node_synced('edge',id) AND proxy_capacity IS NULL ORDER BY id LIMIT 501`, cursor)
	if err != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	defer rows.Close()
	type agent struct {
		ID       string `json:"id"`
		Region   string `json:"region"`
		Capacity struct {
			SNI   int `json:"sni"`
			Route int `json:"route"`
		} `json:"capacity"`
		Diagnostics  AgentDiagnostics `json:"diagnostics"`
		Status       string           `json:"status"`
		RegisteredAt time.Time        `json:"registered_at"`
		LastSeenAt   time.Time        `json:"last_seen_at"`
	}
	agents := make([]agent, 0, 500)
	next := ""
	for rows.Next() {
		var a agent
		if err := rows.Scan(&a.ID, &a.Region, &a.Capacity.SNI, &a.Capacity.Route, &a.Status, &a.RegisteredAt, &a.LastSeenAt, &a.Diagnostics); err != nil {
			writeJSONError(w, 500, "snapshot unavailable")
			return
		}
		if len(agents) == 500 {
			next = agents[499].ID
			break
		}
		if !agentOnline(a.Status, a.LastSeenAt, h.offlineAfter) {
			a.Status = "offline"
		}
		agents = append(agents, a)
	}
	if rows.Err() != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	rows.Close()
	// Recheck revision after reading to avoid returning a mixed page.
	var current int64
	if err = tx.QueryRow(r.Context(), `SELECT last_value FROM network_agent_health_revision_seq`).Scan(&current); err != nil || current != revision {
		writeJSONError(w, http.StatusConflict, "agent inventory changed; retry")
		return
	}
	if err = tx.Commit(r.Context()); err != nil {
		writeJSONError(w, 500, "snapshot unavailable")
		return
	}
	response := map[string]any{"revision": revision, "agents": agents}
	if next != "" {
		response["next_cursor"] = next
	}
	writeJSON(w, 200, response)
}

func (h *Handler) writeAgentState(w http.ResponseWriter, r *http.Request, id string) {
	disabled, version, err := nodestatus.Exchange(r, h.db, "edge", id)
	if err != nil {
		writeJSONError(w, 503, "node status unavailable")
		return
	}
	w.Header().Set("X-Node-Disabled", strconv.FormatBool(disabled))
	w.Header().Set("X-Node-Version", strconv.FormatInt(version, 10))
	writeJSON(w, 200, map[string]any{"ok": true})
}
