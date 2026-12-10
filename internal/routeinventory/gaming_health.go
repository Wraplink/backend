package routeinventory

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type gamingHealthRequest struct {
	Kind          string    `json:"kind"`
	TargetIP      string    `json:"targetIp"`
	Domain        string    `json:"domain"`
	AgentID       string    `json:"agentId"`
	Success       *bool     `json:"success"`
	LatencyMs     *float64  `json:"latencyMs"`
	CheckedAt     time.Time `json:"checkedAt"`
	FailureReason string    `json:"failureReason"`
}

func (h Handler) ReportGamingHealth(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(os.Getenv("WRAPLINK_FORWARDING_MONITOR_KEY"))
	if key == "" || h.DB == nil {
		http.Error(w, "monitoring unavailable", 503)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Forwarding-Monitor-Key")), []byte(key)) != 1 {
		http.Error(w, "unauthorized", 401)
		return
	}
	var req gamingHealthRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", 400)
		return
	}
	req.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(req.Domain), "."))
	req.AgentID = strings.TrimSpace(req.AgentID)
	ip := net.ParseIP(req.TargetIP)
	controllerProbe := req.Kind == "gaming_dns" || req.Kind == "developer_dns"
	edgeProbe := req.Kind == "sni" || req.Kind == "origin_dns"
	now := time.Now().UTC()
	req.CheckedAt = req.CheckedAt.UTC().Truncate(time.Microsecond)
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() || net.ParseIP(req.Domain) != nil || req.Success == nil || len(req.Domain) == 0 || len(req.Domain) > 253 ||
		len(req.AgentID) > 128 || len(req.FailureReason) > 512 ||
		(!controllerProbe && !edgeProbe) ||
		(controllerProbe && req.AgentID != "") || (edgeProbe && req.AgentID == "") ||
		req.CheckedAt.Before(now.Add(-2*time.Minute)) || req.CheckedAt.After(now.Add(30*time.Second)) {
		http.Error(w, "invalid measurement", 400)
		return
	}
	for _, label := range strings.Split(req.Domain, ".") {
		if len(label) == 0 || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			http.Error(w, "invalid domain", 400)
			return
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				http.Error(w, "invalid domain", 400)
				return
			}
		}
	}
	if *req.Success {
		if req.LatencyMs == nil || math.IsNaN(*req.LatencyMs) || math.IsInf(*req.LatencyMs, 0) || *req.LatencyMs < 0 || *req.LatencyMs >= 60000 || req.FailureReason != "" {
			http.Error(w, "invalid successful measurement", 400)
			return
		}
	} else if req.LatencyMs != nil {
		http.Error(w, "invalid failed measurement", 400)
		return
	}
	allowed, err := gamingTargetAllowed(os.Getenv("WRAPLINK_GAMING_PROBE_TARGETS"), req.Kind, ip.String(), req.Domain, req.AgentID)
	if err != nil {
		http.Error(w, "monitoring targets unavailable", 503)
		return
	}
	if !allowed {
		http.Error(w, "monitoring target not configured", 403)
		return
	}
	ctx := r.Context()
	tx, err := h.DB.Begin(ctx)
	if err != nil {
		http.Error(w, "database unavailable", 503)
		return
	}
	defer tx.Rollback(ctx)
	if edgeProbe {
		var exists bool
		err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM network_agent_health WHERE id=$1)", req.AgentID).Scan(&exists)
		if err != nil {
			http.Error(w, "agent lookup failed", 500)
			return
		}
		if !exists {
			http.Error(w, "agent not found", 404)
			return
		}
	}
	// Serialize observations even before the first row exists.
	lockKey := "gaming-health:" + req.Kind + "|" + ip.String() + "|" + req.Domain + "|" + req.AgentID
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", lockKey); err != nil {
		http.Error(w, "health lock failed", 500)
		return
	}
	previous := forwardingState{Status: "unverified"}
	var last time.Time
	err = tx.QueryRow(ctx, `SELECT status,consecutive_failures,consecutive_successes,last_checked_at
 FROM network_gaming_probe_health WHERE kind=$1 AND target_ip=$2::inet AND domain=$3 AND agent_id=$4`,
		req.Kind, ip.String(), req.Domain, req.AgentID).Scan(&previous.Status, &previous.Failures, &previous.Successes, &last)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "health lookup failed", 500)
		return
	}
	if !last.IsZero() && !req.CheckedAt.After(last) {
		http.Error(w, "duplicate or out-of-order measurement", 409)
		return
	}
	if !last.IsZero() && req.CheckedAt.Sub(last) > 2*time.Minute {
		previous = forwardingState{Status: "unverified"}
	}
	next := nextForwardingState(previous, *req.Success)
	var lastSuccess any
	if *req.Success {
		lastSuccess = req.CheckedAt
	}
	_, err = tx.Exec(ctx, `INSERT INTO network_gaming_probe_health
 (kind,target_ip,domain,agent_id,status,latency_ms,consecutive_failures,consecutive_successes,last_checked_at,last_success_at,failure_reason)
 VALUES($1,$2::inet,$3,$4,$5,$6,$7,$8,$9,$10,$11)
 ON CONFLICT(kind,target_ip,domain,agent_id) DO UPDATE SET
 status=EXCLUDED.status,latency_ms=EXCLUDED.latency_ms,consecutive_failures=EXCLUDED.consecutive_failures,
 consecutive_successes=EXCLUDED.consecutive_successes,last_checked_at=EXCLUDED.last_checked_at,
 last_success_at=COALESCE(EXCLUDED.last_success_at,network_gaming_probe_health.last_success_at),
 failure_reason=EXCLUDED.failure_reason,updated_at=now()`,
		req.Kind, ip.String(), req.Domain, req.AgentID, next.Status, req.LatencyMs, next.Failures, next.Successes, req.CheckedAt, lastSuccess, req.FailureReason)
	if err != nil {
		http.Error(w, "health update failed", 500)
		return
	}
	if err = tx.Commit(ctx); err != nil {
		http.Error(w, "health commit failed", 500)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": next.Status, "lastCheckedAt": req.CheckedAt})
}
