package proxycredentials

import (
	"context"
	"github.com/google/uuid"
	"log/slog"
	"net/http"
)

// The edge has no offline allowlist. Acknowledge receipt of the exact binding
// before the backend can issue a ticket for a live peer.
func (s Store) pending(ctx context.Context, node string) ([]uuid.UUID, error) {
	rows, err := s.DB.Query(ctx, `SELECT id FROM proxy_credentials WHERE proxy_node_id=$1 AND EXISTS (SELECT FROM ready_proxy_ip_nodes WHERE id=$1) AND revoked_at IS NULL AND applied_at IS NULL AND created_at>clock_timestamp()-interval '6 seconds' ORDER BY created_at LIMIT 100`, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
func (s Store) apply(ctx context.Context, node string, ids []uuid.UUID) error {
	tag, err := s.DB.Exec(ctx, `WITH applied AS (UPDATE proxy_credentials SET applied_at=clock_timestamp() WHERE proxy_node_id=$1 AND EXISTS (SELECT FROM ready_proxy_ip_nodes WHERE id=$1) AND id=ANY($2) AND applied_at IS NULL AND revoked_at IS NULL AND created_at>clock_timestamp()-interval '6 seconds' RETURNING entitlement_id) DELETE FROM network_proxy_recovery WHERE entitlement_id IN (SELECT entitlement_id FROM applied)`, node, ids)
	if err == nil && tag.RowsAffected() > 0 {
		slog.InfoContext(ctx, "proxy session failover succeeded", "node_id", node, "sessions", tag.RowsAffected())
	}
	return err
}
func (h *Handler) ApplyBindings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node string      `json:"node_id"`
		IDs  []uuid.UUID `json:"bindings"`
	}
	if !decodeUsage(w, r, &in) || !h.authorizedNode(r, in.Node) || len(in.IDs) > 100 {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	if err := h.Store.apply(r.Context(), in.Node, in.IDs); err != nil {
		respond(w, 503, map[string]string{"error": "unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
