package routeinventory

import (
	"encoding/json"
	"net/http"
	"os"
)

func (h Handler) AdminGamingHealth(w http.ResponseWriter, r *http.Request) {
	raw := os.Getenv("WRAPLINK_GAMING_PROBE_TARGETS")
	w.Header().Set("Content-Type", "application/json")
	if raw == "" {
		_, _ = w.Write([]byte("[]"))
		return
	}
	var targets []gamingTarget
	if h.DB == nil || len(raw) > 65536 || json.Unmarshal([]byte(raw), &targets) != nil || len(targets) > 256 {
		http.Error(w, "monitoring unavailable", 503)
		return
	}
	var result json.RawMessage
	err := h.DB.QueryRow(r.Context(), `WITH targets AS (
 SELECT DISTINCT t.kind, host(t."targetIp"::inet) AS ip,
 lower(rtrim(btrim(t.domain), '.')) AS domain, btrim(coalesce(t."agentId", '')) AS agent
 FROM jsonb_to_recordset($1::jsonb) AS t(kind text, "targetIp" text, domain text, "agentId" text)
 )
 SELECT coalesce(jsonb_agg(jsonb_build_object(
 'kind',t.kind,'targetIp',t.ip,'domain',t.domain,'agentId',t.agent,
 'status',CASE WHEN h.last_checked_at >= now()-interval '120 seconds' THEN h.status ELSE 'unverified' END,
 'latencyMs',CASE WHEN h.last_checked_at >= now()-interval '120 seconds' THEN h.latency_ms ELSE NULL END,
 'lastCheckedAt',h.last_checked_at,'lastSuccessAt',h.last_success_at,
 'failureReason',CASE WHEN h.last_checked_at >= now()-interval '120 seconds' THEN h.failure_reason ELSE '' END
 ) ORDER BY t.kind,t.ip,t.domain,t.agent),'[]'::jsonb)
 FROM targets t LEFT JOIN network_gaming_probe_health h
 ON h.kind=t.kind AND h.target_ip=t.ip::inet AND h.domain=t.domain AND h.agent_id=t.agent`, raw).Scan(&result)
	if err != nil {
		http.Error(w, "monitoring lookup failed", 500)
		return
	}
	_, _ = w.Write(result)
}
