package proxycredentials

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"backend/internal/requestcontext"
	"github.com/google/uuid"
)

// ReconcileUsage accepts confirmed final counters from a network operator.
// The router must require the network-manage permission.
func (h *Handler) ReconcileUsage(w http.ResponseWriter, r *http.Request) {
	actor, ok := requestcontext.UserID(r.Context())
	if !ok {
		respond(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	var in struct {
		ID       uuid.UUID `json:"id"`
		Upload   *int64    `json:"upload_bytes"`
		Download *int64    `json:"download_bytes"`
		Evidence string    `json:"evidence"`
	}
	if !decodeUsage(w, r, &in) || in.ID == uuid.Nil || in.Upload == nil || in.Download == nil {
		respond(w, 400, map[string]string{"error": "confirmed counters and evidence required"})
		return
	}
	if err := h.Store.reconcile(r.Context(), actor, in.ID, *in.Upload, *in.Download, in.Evidence); err != nil {
		respond(w, 409, map[string]string{"error": "reconciliation rejected"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(204)
}

func (s Store) reconcile(ctx context.Context, actor, id uuid.UUID, up, down int64, evidence string) error {
	evidence = strings.TrimSpace(evidence)
	if actor == uuid.Nil || id == uuid.Nil || evidence == "" || len(evidence) > 1000 {
		return errors.New("invalid usage reconciliation")
	}
	var node string
	if err := s.DB.QueryRow(ctx, "SELECT node_id FROM proxy_usage_reservations WHERE id=$1", id).Scan(&node); err != nil {
		return err
	}
	return s.settle(ctx, node, id, up, down, actor, evidence)
}

// settlementReconciled only acknowledges an operator settlement for this node.
func (s Store) settlementReconciled(ctx context.Context, node string, id uuid.UUID) (bool, error) {
	var reconciled bool
	err := s.DB.QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM proxy_usage_reservations
		WHERE id=$1 AND node_id=$2
		AND settled_at IS NOT NULL AND reconciled_by IS NOT NULL
	)`, id, node).Scan(&reconciled)
	return reconciled, err
}

func (h *Handler) ReconciledUsage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node string    `json:"node_id"`
		ID   uuid.UUID `json:"reservation_id"`
	}
	if !decodeUsage(w, r, &in) || in.ID == uuid.Nil {
		respond(w, 400, map[string]string{"error": "invalid reconciliation request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	complete, err := h.Store.settlementReconciled(r.Context(), in.Node, in.ID)
	if err != nil {
		respond(w, 503, map[string]string{"error": "reconciliation status unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	respond(w, 200, map[string]bool{"reconciled": complete})
}
