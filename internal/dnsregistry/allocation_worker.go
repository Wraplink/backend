package dnsregistry

import (
 "context"
 "log/slog"
 "time"
)

// RunSharedAllocationWorker reconciles immediately and periodically until shutdown.
// The database revision lock serializes reconciliation across backend replicas.
func (h *Handler) RunSharedAllocationWorker(ctx context.Context) {
 if !h.SharedAllocationsEnabled() { return }
 ticker := time.NewTicker(5 * time.Second)
 defer ticker.Stop()
 for {
  if ctx.Err() != nil { return }
  runCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
  err := ReconcileAllocations(runCtx, h.db)
  cancel()
  if err != nil && ctx.Err() == nil {
   slog.Error("shared allocation reconciliation failed", "error", err)
  }
  select {
  case <-ctx.Done(): return
  case <-ticker.C:
  }
 }
}
