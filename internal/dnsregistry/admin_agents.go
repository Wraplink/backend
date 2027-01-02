package dnsregistry

import (
	"encoding/json"
	"net/http"
	"time"
)

// AdminAgents exposes Backend-authoritative agent health to authenticated administrators.
// The caller must enforce administrator authorization at the router.
func (h *Handler) AdminAgents(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if h.db == nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	rows, err := h.db.Query(r.Context(), `SELECT h.id,h.region,h.status,h.diagnostics,h.sni_capacity,h.route_capacity,h.proxy_capacity,h.registered_at,h.last_seen_at,
 EXISTS (SELECT 1 FROM network_route_agent_ips ip WHERE ip.agent_id=h.id AND ip.enabled=true),
 COALESCE((SELECT jsonb_agg(jsonb_build_object('targetIp',host(ip.public_ip),'protocol',p.protocol,'status',CASE WHEN f.last_checked_at >= now()-interval '120 seconds' THEN f.status ELSE 'unverified' END,'lastCheckedAt',f.last_checked_at,'lastSuccessAt',f.last_success_at,'latencyMs',CASE WHEN f.last_checked_at >= now()-interval '120 seconds' THEN f.latency_ms ELSE NULL END) ORDER BY ip.public_ip,p.protocol) FROM network_route_agent_ips ip CROSS JOIN (VALUES ('tcp'),('udp')) p(protocol) LEFT JOIN network_agent_forwarding_health f ON f.agent_ip_id=ip.id AND f.agent_id=ip.agent_id AND f.protocol=p.protocol WHERE ip.agent_id=h.id AND ip.enabled=true),'[]'::jsonb)
 FROM network_agent_health h ORDER BY h.id LIMIT 5001`)
	if err != nil {
		http.Error(w, "agent health unavailable", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	type agent struct {
		Diagnostics             AgentDiagnostics `json:"diagnostics"`
		ID                      string           `json:"id"`
		Region                  string           `json:"region"`
		Status                  string           `json:"status"`
		SNICapacity             int              `json:"sniCapacity"`
		RouteCapacity           int              `json:"routeCapacity"`
		ProxyCapacity           *int             `json:"proxyCapacity,omitempty"`
		RegisteredAt            time.Time        `json:"registeredAt"`
		LastSeenAt              time.Time        `json:"lastSeenAt"`
		Online                  bool             `json:"online"`
		RouteInventoryAvailable bool             `json:"routeInventoryAvailable"`
		FullRouteStatus         string           `json:"fullRouteStatus"`
		ForwardingHealth        json.RawMessage  `json:"forwardingHealth"`
	}
	agents := make([]agent, 0)
	for rows.Next() {
		var a agent
		if err := rows.Scan(&a.ID, &a.Region, &a.Status, &a.Diagnostics, &a.SNICapacity, &a.RouteCapacity, &a.ProxyCapacity, &a.RegisteredAt, &a.LastSeenAt, &a.RouteInventoryAvailable, &a.ForwardingHealth); err != nil {
			http.Error(w, "agent health unavailable", 500)
			return
		}
		a.Online = agentOnline(a.Status, a.LastSeenAt, h.offlineAfter)
		switch {
		case !a.Online:
			a.FullRouteStatus = "offline"
		case a.RouteCapacity <= 0:
			a.FullRouteStatus = "disabled"
		case !a.RouteInventoryAvailable:
			a.FullRouteStatus = "unavailable"
		default:
			a.FullRouteStatus = "provisioned"
		}
		agents = append(agents, a)
		if len(agents) > 5000 {
			http.Error(w, "agent inventory exceeds page limit", http.StatusServiceUnavailable)
			return
		}
	}
	if rows.Err() != nil {
		http.Error(w, "agent health unavailable", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(struct {
		Agents []agent `json:"agents"`
	}{agents})
}

func (h *Handler) HealthTTL() time.Duration {
	if h == nil {
		return 0
	}
	return h.offlineAfter
}
