package proxycredentials

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"time"
)

type Handler struct {
	OfflineAfter time.Duration
	Store        Store
	NodeTokens   map[string]string
	Endpoints    []NodeEndpoint
}

func respond(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (h *Handler) Authenticate(w http.ResponseWriter, r *http.Request) {
	deny := func() { respond(w, 401, map[string]string{"error": "access denied"}) }
	var input struct {
		NodeID        string `json:"node_id"`
		ClientIP      string `json:"client_ip"`
		Listener      string `json:"listener"`
		Authorization string `json:"authorization"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil {
		deny()
		return
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		deny()
		return
	}
	token, ok := h.NodeTokens[input.NodeID]
	provided, valid := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(provided))
	if !ok || !valid || len(token) < 32 || subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		deny()
		return
	}
	ip, parseErr := netip.ParseAddr(input.ClientIP)
	if input.Authorization != "session-ip" || parseErr != nil || ip.Zone() != "" {
		deny()
		return
	}
	grant, err := h.Store.validateIP(r.Context(), input.NodeID, ip.Unmap(), input.Listener)
	if err != nil {
		deny()
		return
	}
	grant, err = h.Store.issueTicket(r.Context(), input.NodeID, grant)
	if err != nil {
		deny()
		return
	}
	respond(w, 200, grant)
}

func (h *Handler) Renew(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node     string    `json:"node_id"`
		Ticket   string    `json:"ticket"`
		TunnelID uuid.UUID `json:"tunnel_id"`
	}
	deny := func() { respond(w, 401, map[string]string{"error": "access denied"}) }
	if !decodeUsage(w, r, &in) || !h.authorizedNode(r, in.Node) {
		deny()
		return
	}
	grant, err := h.Store.renewTicket(r.Context(), in.Node, in.TunnelID, in.Ticket)
	if err != nil {
		deny()
		return
	}
	respond(w, 200, grant)
}
