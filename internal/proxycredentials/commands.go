package proxycredentials

import (
	"backend/internal/networksessions"
	"backend/internal/nodestatus"
	"github.com/google/uuid"
	"net/http"
)

func (h *Handler) Commands(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node string `json:"node_id"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	repo := networksessions.Repository{DB: h.Store.DB}
	commands, err := repo.PendingForAgent(r.Context(), in.Node, 100)
	if err != nil {
		respond(w, 503, map[string]string{"error": "commands unavailable"})
		return
	}
	out := make([]map[string]string, 0, len(commands))
	for _, c := range commands {
		out = append(out, map[string]string{"commandId": c.ID.String(), "agentSessionId": c.AgentSessionID})
	}
	disabled, version, err := nodestatus.Exchange(r, h.Store.DB, "proxy", in.Node)
	if err != nil {
		respond(w, 503, map[string]string{"error": "node state unavailable"})
		return
	}
	if !disabled && h.Store.recoverBindings(r.Context(), in.Node) != nil {
		respond(w, 503, map[string]string{"error": "recovery unavailable"})
		return
	}
	ids, err := h.Store.pending(r.Context(), in.Node)
	if err != nil {
		respond(w, 503, map[string]string{"error": "unavailable"})
		return
	}
	respond(w, 200, map[string]any{"commands": out, "disabled": disabled, "version": version, "bindings": ids})
}
func (h *Handler) Acknowledge(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node    string    `json:"node_id"`
		ID      uuid.UUID `json:"command_id"`
		Success bool      `json:"success"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	repo := networksessions.Repository{DB: h.Store.DB}
	status := networksessions.CommandFailed
	code := "session_not_found"
	if in.Success {
		status = networksessions.CommandSucceeded
		code = ""
	}
	if err := repo.Acknowledge(r.Context(), in.Node, in.ID, status, code); err != nil {
		respond(w, 409, map[string]string{"error": "acknowledgement rejected"})
		return
	}
	w.WriteHeader(204)
}
