package dnsregistry

import (
 "net/http"
 "os"
 "strings"
)

// SharedAllocationSnapshot is read-only and uses the existing internal
// network control authentication. It does not expose lifecycle mutations.
func (h *Handler) SharedAllocationSnapshot(w http.ResponseWriter, r *http.Request) {
 if !h.agentAuthorized(w, r) { return }
 snapshot, err := ReadAllocationSnapshot(r.Context(), h.db)
 if err != nil {
  writeJSONError(w, http.StatusServiceUnavailable, "allocation snapshot unavailable")
  return
 }
 w.Header().Set("Cache-Control", "no-store")
 writeJSON(w, http.StatusOK, snapshot)
}

// SharedAllocationsEnabled is deliberately opt-in during migration.
func (h *Handler) SharedAllocationsEnabled() bool {
 return h.Enabled() && h.db != nil && strings.EqualFold(strings.TrimSpace(os.Getenv("WRAPLINK_SHARED_ALLOCATIONS_ENABLED")), "true")
}
