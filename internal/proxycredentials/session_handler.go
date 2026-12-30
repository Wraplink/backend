package proxycredentials

import (
	"errors"
	"github.com/jackc/pgx/v5/pgconn"
	"net/http"
)

func (h *Handler) RegisterNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Node        string `json:"node_id"`
		SessionOnly bool   `json:"session_only"`
		Region      string `json:"region"`
		Capacity    int    `json:"capacity"`
		HTTPPort    int    `json:"http_port"`
		SOCKS5UDP   bool   `json:"socks5_udp"`
		SOCKS5Port  int    `json:"socks5_port"`
	}
	if !decodeUsage(w, r, &in) || !in.SessionOnly {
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
		// Fixed categories for authenticated nodes only. Never return SQL or input.
		reason := "database"
		var pg *pgconn.PgError
		switch {
		case errors.Is(err, errInvalidReport):
			reason = "invalid_report"
		case errors.Is(err, errClockLead):
			reason = "clock_skew"
		case errors.Is(err, errReportRejected):
			reason = "ownership_or_state"
		case errors.As(err, &pg):
			switch pg.Code {
			case "40P01":
				reason = "deadlock"
			case "40001":
				reason = "serialization"
			case "23514":
				reason = "constraint"
			}
		}
		w.Header().Set("X-Proxy-Report-Error", reason)
		respond(w, 409, map[string]string{"error": "session rejected"})
		return
	}
	w.WriteHeader(204)
}
