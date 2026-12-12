package dnsregistry

import (
	"encoding/json"
	"io"
	"net/http"
)

// ConnectionLifecycle is restricted to network managers by the admin router.
func (h *Handler) ConnectionLifecycle(w http.ResponseWriter, r *http.Request) {
	var settings struct {
		Enabled *bool `json:"enabled"`
		Minutes int   `json:"minutes"`
	}
	query := "SELECT enabled,minutes FROM connection_lifecycle WHERE singleton"
	var args []any
	if r.Method == http.MethodPut {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		d.DisallowUnknownFields()
		if d.Decode(&settings) != nil || d.Decode(new(any)) != io.EOF || settings.Enabled == nil || settings.Minutes < 1 || settings.Minutes > 525600 {
			writeJSONError(w, 400, "invalid connection settings")
			return
		}
		query = "UPDATE connection_lifecycle SET enabled=$1, minutes=$2 WHERE singleton RETURNING enabled,minutes"
		args = []any{*settings.Enabled, settings.Minutes}
	}
	if h.db == nil || h.db.QueryRow(r.Context(), query, args...).Scan(&settings.Enabled, &settings.Minutes) != nil {
		writeJSONError(w, 503, "connection settings unavailable")
		return
	}
	writeJSON(w, 200, settings)
}
