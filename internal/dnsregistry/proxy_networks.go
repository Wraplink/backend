package dnsregistry

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/netip"

	"github.com/jackc/pgx/v5"
)

func (h *Handler) proxyBlockedNetworks(ctx context.Context) ([]string, error) {
	rows, err := h.db.Query(ctx, "SELECT network::text FROM proxy_blocked_networks ORDER BY network")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0)
	return pgx.AppendRows(out, rows, pgx.RowTo[string])
}

func (h *Handler) AdminProxyBlockedNetworks(w http.ResponseWriter, r *http.Request) {
	if h.db == nil {
		writeJSONError(w, 503, "policy database unavailable")
		return
	}
	if r.Method == http.MethodPut {
		var networks []string
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536))
		if decoder.Decode(&networks) != nil || networks == nil || len(networks) > 1024 || decoder.Decode(new(any)) != io.EOF {
			writeJSONError(w, 400, "expected up to 1024 IPv4 or IPv6 CIDRs")
			return
		}
		for i, value := range networks {
			prefix, err := netip.ParsePrefix(value)
			if err != nil || prefix.Addr().Is4In6() || prefix.Masked() != prefix {
				writeJSONError(w, 400, "invalid or non-canonical network CIDR")
				return
			}
			networks[i] = prefix.String()
		}
		err := pgx.BeginFunc(r.Context(), h.db, func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), "LOCK TABLE proxy_blocked_networks IN SHARE ROW EXCLUSIVE MODE"); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), "DELETE FROM proxy_blocked_networks"); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), "INSERT INTO proxy_blocked_networks SELECT DISTINCT unnest($1::text[]::cidr[])", networks)
			return err
		})
		if err != nil {
			writeJSONError(w, 500, "cannot update Proxy network restrictions")
			return
		}
	}
	networks, err := h.proxyBlockedNetworks(r.Context())
	if err != nil {
		writeJSONError(w, 500, "cannot read Proxy network restrictions")
		return
	}
	writeJSON(w, 200, networks)
}
