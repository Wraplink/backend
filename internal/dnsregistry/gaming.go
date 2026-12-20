package dnsregistry

import (
	"encoding/json"
	"io"
	"net/http"
)

func (h *Handler) PutGamingStrategy(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Strategy string `json:"strategy"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || (input.Strategy != "selective" && input.Strategy != "hijack_all") {
		writeJSONError(w, 400, "invalid Gaming DNS strategy")
		return
	}
	if h.db == nil {
		writeJSONError(w, 503, "domain policy database unavailable")
		return
	}
	var revision int64
	if err := h.db.QueryRow(r.Context(), `UPDATE network_domain_policy_revision SET gaming_dns_strategy=$1, revision=revision+1, updated_at=now() WHERE singleton RETURNING revision`, input.Strategy).Scan(&revision); err != nil {
		writeJSONError(w, 500, "cannot save Gaming DNS strategy")
		return
	}
	writeJSON(w, 200, map[string]any{"revision": revision, "gaming_dns_strategy": input.Strategy})
}
