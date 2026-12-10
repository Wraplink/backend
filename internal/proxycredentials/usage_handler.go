package proxycredentials

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"github.com/google/uuid"
	"io"
	"net/http"
	"strings"
)

func (h *Handler) authorizedNode(r *http.Request, node string) bool {
	token, ok := h.NodeTokens[node]
	provided, valid := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	a, b := sha256.Sum256([]byte(token)), sha256.Sum256([]byte(provided))
	return ok && valid && len(token) >= 32 && subtle.ConstantTimeCompare(a[:], b[:]) == 1
}
func decodeUsage(w http.ResponseWriter, r *http.Request, v any) bool {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	d.DisallowUnknownFields()
	if d.Decode(v) != nil {
		return false
	}
	var extra any
	return d.Decode(&extra) == io.EOF
}
func (h *Handler) ReserveUsage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node              string    `json:"node_id"`
		Username          string    `json:"username"`
		Password          string    `json:"password"`
		Bytes             int64     `json:"bytes"`
		Ticket            string    `json:"ticket"`
		RequestID         uuid.UUID `json:"request_id"`
		RequireActivation bool      `json:"require_activation"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	var grant Grant
	var err error
	if in.Ticket == "" {
		// Permit the previous edge protocol during a staged rollout.
		grant, err = h.Store.Validate(r.Context(), in.Username, in.Password)
	} else {
		var id uuid.UUID
		id, err = h.ticketCredential(in.Node, in.Ticket)
		if err == nil {
			grant, err = h.Store.ValidateTicket(r.Context(), id)
		}
	}
	if err != nil {
		respond(w, 403, map[string]string{"error": "access denied"})
		return
	}
	v, err := h.Store.reserve(r.Context(), in.Node, grant.CredentialID, in.Bytes, in.RequestID, in.RequireActivation)
	if err != nil {
		respond(w, 409, map[string]string{"error": "allowance unavailable"})
		return
	}
	respond(w, 201, v)
}
func (h *Handler) SettleUsage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node     string    `json:"node_id"`
		ID       uuid.UUID `json:"reservation_id"`
		Upload   int64     `json:"upload_bytes"`
		Download int64     `json:"download_bytes"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	if err := h.Store.Settle(r.Context(), in.Node, in.ID, in.Upload, in.Download); err != nil {
		respond(w, 409, map[string]string{"error": "settlement rejected"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(204)
}

func (h *Handler) ActivateUsage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node string    `json:"node_id"`
		ID   uuid.UUID `json:"reservation_id"`
	}
	if !decodeUsage(w, r, &in) || in.ID == uuid.Nil {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	if err := h.Store.Activate(r.Context(), in.Node, in.ID); err != nil {
		respond(w, 409, map[string]string{"error": "activation rejected"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(204)
}
