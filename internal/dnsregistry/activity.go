package dnsregistry

import (
	"crypto/subtle"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// DNSActivity accepts no query names or addresses. The controller resolves
// the packet source against its authorized snapshot before reporting.
func (h *Handler) DNSActivity(w http.ResponseWriter, r *http.Request) {
	if h.db == nil || !h.Enabled() {
		writeJSONError(w, 503, "activity unavailable")
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Network-Control-Key")), []byte(h.controlKey)) != 1 {
		writeJSONError(w, 401, "unauthorized")
		return
	}
	var batch struct {
		Controller string               `json:"controller"`
		Activity   map[string]time.Time `json:"activity"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&batch) != nil || dec.Decode(new(any)) != io.EOF || len(batch.Activity) == 0 || len(batch.Activity) > 250 {
		writeJSONError(w, 400, "invalid activity")
		return
	}
	registered := false
	for _, node := range h.store.List(0) {
		if node.ID == batch.Controller {
			registered = true
			break
		}
	}
	if !registered {
		writeJSONError(w, 403, "unregistered controller")
		return
	}
	ids := make([]uuid.UUID, 0, len(batch.Activity))
	times := make([]time.Time, 0, len(batch.Activity))
	now := time.Now()
	for key, at := range batch.Activity {
		id, err := uuid.Parse(key)
		if err != nil || id.String() != key || at.IsZero() || at.After(now.Add(5*time.Minute)) {
			writeJSONError(w, 400, "invalid observation")
			return
		}
		ids = append(ids, id)
		times = append(times, at)
	}
	_, err := h.db.Exec(r.Context(), `UPDATE network_entitlements e SET last_activity_at=least(a.observed,now())
 FROM unnest($1::uuid[],$2::timestamptz[]) AS a(id,observed)
 WHERE e.id=a.id AND e.status='active' AND network_live(e.last_activity_at)
 AND e.last_activity_at<least(a.observed,now())
 AND NOT EXISTS (SELECT FROM user_connection_modes m WHERE m.user_id=e.user_id AND m.mode='proxy')`, ids, times)
	if err != nil {
		writeJSONError(w, 500, "activity unavailable")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
