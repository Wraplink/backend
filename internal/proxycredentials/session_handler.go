package proxycredentials

import "net/http"

func (h *Handler) RegisterNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node       string `json:"node_id"`
		Region     string `json:"region"`
		Capacity   int    `json:"capacity"`
		HTTPPort   int    `json:"http_port"`
		SOCKS5UDP  bool   `json:"socks5_udp"`
		SOCKS5Port int    `json:"socks5_port"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	if err := h.Store.registerNode(r.Context(), in.Node, in.Region, in.Capacity, in.SOCKS5UDP, in.HTTPPort, in.SOCKS5Port); err != nil {
		respond(w, 409, map[string]string{"error": "registration rejected"})
		return
	}
	w.WriteHeader(204)
}
func (h *Handler) ReportSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node   string        `json:"node_id"`
		Report SessionReport `json:"report"`
	}
	if !decodeUsage(w, r, &in) {
		respond(w, 400, map[string]string{"error": "invalid request"})
		return
	}
	if !h.authorizedNode(r, in.Node) {
		respond(w, 401, map[string]string{"error": "access denied"})
		return
	}
	if err := h.Store.ReportSession(r.Context(), in.Node, in.Report); err != nil {
		respond(w, 409, map[string]string{"error": "session rejected"})
		return
	}
	w.WriteHeader(204)
}
