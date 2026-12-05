package dnsregistry

import "net/http"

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
