package routeinventory

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"math"
	"net"
	"net/http"
	"os"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type ForwardingHealthRequest struct {
	AgentID       string    `json:"agentId"`
	TargetIP      string    `json:"targetIp"`
	Protocol      string    `json:"protocol"`
	Success       bool      `json:"success"`
	LatencyMs     *float64  `json:"latencyMs,omitempty"`
	CheckedAt     time.Time `json:"checkedAt"`
	FailureReason string   `json:"failureReason,omitempty"`
}

type forwardingState struct {
	Status string
	Failures int
	Successes int
}

func nextForwardingState(previous forwardingState, success bool) forwardingState {
	if success {
		successes := previous.Successes + 1
		if successes > 2 { successes = 2 }
		status := previous.Status
		if status == "" { status = "unverified" }
		if successes >= 2 { status = "healthy" }
		if status == "healthy" { successes = 2 }
		return forwardingState{Status: status, Successes: successes}
	}
	failures := previous.Failures + 1
	if failures > 3 { failures = 3 }
	status := "degraded"
	if failures >= 3 || previous.Status == "unhealthy" { status = "unhealthy" }
	return forwardingState{Status: status, Failures: failures}
}

// ReportForwardingHealth accepts a probe observation for an enabled IP owned by the reporting agent.
func (h Handler) ReportForwardingHealth(w http.ResponseWriter, r *http.Request) {
	key := strings.TrimSpace(os.Getenv("WRAPLINK_FORWARDING_MONITOR_KEY"))
	if key == "" || h.DB == nil {
		http.Error(w, "monitoring unavailable", http.StatusServiceUnavailable)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Forwarding-Monitor-Key")), []byte(key)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	var req ForwardingHealthRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	if dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	req.AgentID = strings.TrimSpace(req.AgentID)
	req.TargetIP = strings.TrimSpace(req.TargetIP)
	req.Protocol = strings.ToLower(strings.TrimSpace(req.Protocol))
	ip := net.ParseIP(req.TargetIP)
	now := time.Now().UTC()
	if req.AgentID == "" || len(req.AgentID) > 128 || ip == nil ||
		(req.Protocol != "tcp" && req.Protocol != "udp") ||
		req.CheckedAt.IsZero() || req.CheckedAt.After(now.Add(30*time.Second)) ||
		req.CheckedAt.Before(now.Add(-2*time.Minute)) ||
		len(req.FailureReason) > 512 {
		http.Error(w, "invalid measurement", http.StatusBadRequest)
		return
	}
	if req.Success {
		if req.LatencyMs == nil || math.IsNaN(*req.LatencyMs) || math.IsInf(*req.LatencyMs, 0) || *req.LatencyMs < 0 || *req.LatencyMs >= 60000 || req.FailureReason != "" {
			http.Error(w, "successful measurement requires valid latency and no failure reason", http.StatusBadRequest)
			return
		}
	} else if req.LatencyMs != nil {
		http.Error(w, "failed measurement must not include latency", http.StatusBadRequest)
		return
	}
	tx, err := h.DB.Begin(r.Context())
	if err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	defer tx.Rollback(r.Context())

	var ipID string
	err = tx.QueryRow(r.Context(), `SELECT id::text FROM network_route_agent_ips
 WHERE agent_id=$1 AND public_ip=$2::inet AND enabled=true FOR UPDATE`, req.AgentID, ip.String()).Scan(&ipID)
	if errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "agent or enabled route IP not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, "inventory lookup failed", http.StatusInternalServerError)
		return
	}

	previous := forwardingState{Status: "unverified"}
	var lastChecked time.Time
	err = tx.QueryRow(r.Context(), `SELECT status,consecutive_failures,consecutive_successes,last_checked_at
 FROM network_agent_forwarding_health WHERE agent_ip_id=$1::uuid AND agent_id=$2 AND protocol=$3 FOR UPDATE`,
		ipID, req.AgentID, req.Protocol).Scan(&previous.Status, &previous.Failures, &previous.Successes, &lastChecked)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		http.Error(w, "health lookup failed", http.StatusInternalServerError)
		return
	}
	if err == nil && !req.CheckedAt.After(lastChecked) {
		http.Error(w, "duplicate or out-of-order measurement", http.StatusConflict)
		return
	}
	if !lastChecked.IsZero() && req.CheckedAt.Sub(lastChecked) > 2*time.Minute {
		previous = forwardingState{Status: "unverified"}
	}
	next := nextForwardingState(previous, req.Success)
	var latency any
	if req.LatencyMs != nil { latency = *req.LatencyMs }
	var lastSuccess any
	if req.Success { lastSuccess = req.CheckedAt }
	_, err = tx.Exec(r.Context(), `INSERT INTO network_agent_forwarding_health
 (agent_ip_id,agent_id,protocol,status,latency_ms,consecutive_failures,consecutive_successes,last_checked_at,last_success_at,failure_reason,updated_at)
 VALUES($1::uuid,$2,$3,$4,$5,$6,$7,$8,$9,$10,now())
 ON CONFLICT(agent_ip_id,agent_id,protocol) DO UPDATE SET
 status=EXCLUDED.status,latency_ms=EXCLUDED.latency_ms,
 consecutive_failures=EXCLUDED.consecutive_failures,consecutive_successes=EXCLUDED.consecutive_successes,
 last_checked_at=EXCLUDED.last_checked_at,
 last_success_at=COALESCE(EXCLUDED.last_success_at,network_agent_forwarding_health.last_success_at),
 failure_reason=EXCLUDED.failure_reason,updated_at=now()`,
		ipID, req.AgentID, req.Protocol, next.Status, latency, next.Failures, next.Successes,
		req.CheckedAt, lastSuccess, req.FailureReason)
	if err != nil {
		http.Error(w, "health update failed", http.StatusInternalServerError)
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		http.Error(w, "health commit failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"agentId": req.AgentID, "targetIp": ip.String(), "protocol": req.Protocol,
		"status": next.Status, "consecutiveFailures": next.Failures,
		"consecutiveSuccesses": next.Successes, "lastCheckedAt": req.CheckedAt,
	})
}
