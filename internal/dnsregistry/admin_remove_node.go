package dnsregistry

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func agentOnline(status string, seen time.Time, ttl time.Duration) bool {
	return ttl > 0 && status == "online" && time.Since(seen) < ttl
}

type removalError struct {
	status  int
	Code    string `json:"code"`
	Message string `json:"error"`
}

func (e removalError) Error() string { return e.Message }

var (
	missingNode = removalError{404, "node_not_found", "Node not found. Refresh the list."}
	liveNode    = removalError{409, "node_online", "Node is online. Stop heartbeats and wait for it to go offline."}
)

func (h *Handler) AdminRemoveNode(w http.ResponseWriter, r *http.Request) {
	kind, id := chi.URLParam(r, "type"), strings.TrimSpace(chi.URLParam(r, "id"))
	var err error
	switch {
	case id == "" || len(id) > 128 || strings.ContainsAny(id, "/\\"):
		err = removalError{400, "invalid_id", "Invalid node ID."}
	case h.offlineAfter <= 0:
		err = removalError{503, "missing_threshold", "Configure the offline threshold before removing nodes."}
	case kind == "dns":
		err = h.removeDNS(r.Context(), id)
	case kind != "edge" && kind != "proxy":
		err = removalError{400, "invalid_type", "Invalid node type."}
	case h.db == nil:
		err = removalError{503, "database_unavailable", "Database unavailable. Retry later."}
	default:
		err = h.removeAgent(r.Context(), kind, id)
	}
	if err != nil {
		var problem removalError
		if !errors.As(err, &problem) {
			slog.Error("node removal failed", "type", kind, "node_id", id, "error", err)
			var dbErr *pgconn.PgError
			if errors.As(err, &dbErr) && dbErr.Code == "23503" {
				problem = removalError{409, "dependent_record", "A dependent record still references this node. Refresh and check its assignments."}
			} else {
				problem = removalError{500, "removal_failed", "Could not complete database cleanup. Refresh and retry, then check server logs."}
			}
		}
		writeJSON(w, problem.status, problem)
		return
	}
	slog.Info("admin removed inactive network node", "type", kind, "node_id", id)
	w.WriteHeader(http.StatusNoContent)
}

// Hold the registry lock through the database commit so a failed cleanup
// leaves the DNS entry intact and a new registration cannot be erased.
func (h *Handler) removeDNS(ctx context.Context, id string) error {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	if h.db != nil {
		tx, err := h.db.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		var seen time.Time
		err = tx.QueryRow(ctx, "SELECT last_seen_at FROM network_dns_admin WHERE id=$1 FOR UPDATE", id).Scan(&seen)
		if errors.Is(err, pgx.ErrNoRows) {
			return missingNode
		}
		if err != nil {
			return err
		}
		if !seen.Before(time.Now().Add(-h.offlineAfter)) {
			return liveNode
		}
		if _, err = tx.Exec(ctx, "DELETE FROM content_node_status WHERE kind='dns' AND node_id=$1", id); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, "DELETE FROM network_dns_admin WHERE id=$1", id); err != nil {
			return err
		}
		if err = tx.Commit(ctx); err != nil {
			return err
		}
		delete(h.store.nodes, id)
		return nil
	}
	node, ok := h.store.nodes[id]
	if !ok {
		return missingNode
	}
	if !node.LastSeenAt.Before(time.Now().Add(-h.offlineAfter)) {
		return liveNode
	}
	delete(h.store.nodes, id)
	return nil
}

func (h *Handler) removeAgent(ctx context.Context, kind, id string) error {
	tx, err := h.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	// Serialize with inventory writers and lease mutations.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(722311)"); err != nil {
		return err
	}
	var revision int64
	if err = tx.QueryRow(ctx, "UPDATE network_allocation_revision SET revision=revision+1 WHERE singleton RETURNING revision").Scan(&revision); err != nil {
		return err
	}
	var seen time.Time
	var status string
	var proxy bool
	err = tx.QueryRow(ctx, "SELECT last_seen_at,status,proxy_capacity IS NOT NULL FROM network_agent_health WHERE id=$1 FOR UPDATE", id).Scan(&seen, &status, &proxy)
	if errors.Is(err, pgx.ErrNoRows) {
		return missingNode
	}
	if err != nil {
		return err
	}
	if proxy != (kind == "proxy") {
		return removalError{409, "type_changed", "Node type changed. Refresh the list."}
	}
	if agentOnline(status, seen, h.offlineAfter) {
		return liveNode
	}

	// Lock existing reports before checking freshness. The parent row lock
	// also prevents new sessions and commands from acquiring their FK locks.
	for _, q := range []string{
		"SELECT id FROM network_sessions WHERE agent_id=$1 FOR UPDATE",
		"SELECT id FROM network_route_agent_ips WHERE agent_id=$1 FOR UPDATE",
		"SELECT tunnel_id FROM proxy_tunnel_tickets WHERE node_id=$1 FOR UPDATE",
	} {
		if _, err = tx.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	checks := []struct{ query, code, message string }{
		{"SELECT FROM network_route_assignments a JOIN network_route_agent_ips i ON i.id=a.agent_ip_id WHERE i.agent_id=$1", "route_assignments", "Release this node’s route assignments first."},
		{"SELECT FROM network_allocations WHERE agent_id=$1 AND state IN ('assigned','active') AND expires_at>statement_timestamp()", "active_allocations", "Wait for active allocation leases to expire or move them first."},
		{"SELECT FROM network_sessions WHERE agent_id=$1 AND state<>'disconnected' AND last_report_at>=statement_timestamp()-interval '2 minutes'", "active_sessions", "Disconnect active sessions or wait for their reports to expire."},
		{"SELECT FROM network_disconnect_commands WHERE agent_id=$1 AND state='pending' AND created_at>=statement_timestamp()-interval '2 minutes'", "pending_disconnect", "Wait for pending disconnect commands to finish or expire."},
		{"SELECT FROM proxy_tunnel_tickets WHERE node_id=$1 AND expires_at>statement_timestamp()", "active_tickets", "Wait for proxy tunnel tickets to expire."},
		{"SELECT FROM proxy_usage_reservations WHERE node_id IN ($1,'route:'||$1,'sni:'||$1) AND settled_at IS NULL AND expires_at>statement_timestamp()", "active_reservations", "Wait for active bandwidth reservations to settle or expire."},
	}
	for _, check := range checks {
		var blocked bool
		if err = tx.QueryRow(ctx, "SELECT EXISTS ("+check.query+")", id).Scan(&blocked); err != nil {
			return err
		}
		if blocked {
			return removalError{409, check.code, check.message}
		}
	}
	// Keep accounting history. Pending work without a lease belongs to its
	// domain and can be picked up by another agent.
	for _, q := range []string{
		"DELETE FROM network_disconnect_commands WHERE agent_id=$1",
		"DELETE FROM network_sessions WHERE agent_id=$1",
		"DELETE FROM network_allocations WHERE agent_id=$1 AND (state='failed' OR expires_at<=statement_timestamp())",
		"UPDATE network_allocations SET agent_id=NULL,revision=(SELECT revision FROM network_allocation_revision WHERE singleton) WHERE agent_id=$1 AND state='pending'",
		"DELETE FROM proxy_tunnel_tickets WHERE node_id=$1 AND expires_at<=statement_timestamp()",
		"DELETE FROM network_route_agent_ips WHERE agent_id=$1",
	} {
		if _, err = tx.Exec(ctx, q, id); err != nil {
			return err
		}
	}
	contentKind := "agent"
	if proxy {
		contentKind = "proxy"
	}
	if _, err = tx.Exec(ctx, "DELETE FROM content_node_status WHERE kind=$1 AND node_id=$2", contentKind, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, "DELETE FROM network_agent_health WHERE id=$1 AND last_seen_at=$2 AND status=$3", id, seen, status)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return removalError{409, "heartbeat_changed", "Heartbeat changed. Refresh the list."}
	}
	// Sequence increments are visible before commit. Exclude snapshot readers
	// until the new revision and the deletion can be observed together.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(722312)"); err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, "SELECT nextval('network_agent_health_revision_seq')"); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
