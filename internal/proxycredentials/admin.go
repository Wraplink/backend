package proxycredentials

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

var endpointHost = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)

func (h *Handler) AdminUpdateNode(w http.ResponseWriter, r *http.Request) {
	var in struct {
		NodeEndpoint
		Disabled bool `json:"disabled"`
	}
	if !decodeUsage(w, r, &in) || !endpointHost.MatchString(in.Host) || strings.Contains(in.Host, "..") || !ValidEndpointIPv4(in.PublicIPv4, in.HTTPPort) ||
		in.HTTPPort < 0 || in.HTTPPort > 65535 || in.HTTPSPort < 1 || in.HTTPSPort > 65535 ||
		in.SOCKSPort < 1 || in.SOCKSPort > 65535 || in.HTTPSPort == in.SOCKSPort ||
		in.HTTPPort == in.HTTPSPort || in.HTTPPort == in.SOCKSPort {
		respond(w, http.StatusBadRequest, map[string]string{"error": "invalid proxy endpoint"})
		return
	}
	node := chi.URLParam(r, "nodeID")
	ctx := r.Context()
	tx, err := h.Store.DB.Begin(ctx)
	if err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "nodes unavailable"})
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `SELECT id FROM network_agent_health WHERE proxy_disabled=$2
		AND id=$1 AND proxy_capacity>0 FOR UPDATE`, node, in.Disabled)
	if err != nil || tag.RowsAffected() != 1 {
		respond(w, http.StatusConflict, map[string]string{"error": "proxy node unavailable"})
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO proxy_node_endpoints(node_id,host,public_ipv4,http_port,https_port,socks_port)
		VALUES($1,$2,NULLIF($3,'')::inet,$4,$5,$6) ON CONFLICT (node_id) DO UPDATE SET host=EXCLUDED.host,
		public_ipv4=EXCLUDED.public_ipv4,http_port=EXCLUDED.http_port,https_port=EXCLUDED.https_port,socks_port=EXCLUDED.socks_port`,
		node, in.Host, in.PublicIPv4, in.HTTPPort, in.HTTPSPort, in.SOCKSPort); err != nil {
		respond(w, http.StatusConflict, map[string]string{"error": "node update failed"})
		return
	}
	if in.Disabled {
		if _, err := tx.Exec(ctx, "DELETE FROM proxy_tunnel_tickets WHERE node_id=$1", node); err != nil {
			respond(w, http.StatusConflict, map[string]string{"error": "node update failed"})
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "node update failed"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type ipAuthorization struct {
	ID             uuid.UUID `json:"id"`
	IP             string    `json:"ip"`
	UserID         uuid.UUID `json:"userId"`
	SubscriptionID uuid.UUID `json:"subscriptionId"`
	UsedBytes      int64     `json:"usedBytes"`
}

func (h *Handler) AdminIPAuthorizations(w http.ResponseWriter, r *http.Request) {
	after := uuid.Nil
	if value := r.URL.Query().Get("after"); value != "" {
		var err error
		after, err = uuid.Parse(value)
		if err != nil {
			respond(w, http.StatusBadRequest, map[string]string{"error": "invalid cursor"})
			return
		}
	}
	rows, err := h.Store.DB.Query(r.Context(), `SELECT a.id,host(a.client_ip),a.user_id,a.subscription_id,s.used_bytes
		FROM active_proxy_ip_authorizations a
		JOIN user_subscriptions s ON s.id=a.subscription_id
		JOIN users u ON u.id=a.user_id WHERE a.id>$1
		AND u.account_status='active' AND s.status='active' AND s.starts_at<=now() AND s.expires_at>now()
		AND (s.unlimited_bandwidth OR s.used_bytes<s.data_limit_bytes)
		ORDER BY a.id LIMIT 101`, after)
	if err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "authorizations unavailable"})
		return
	}
	defer rows.Close()
	items := make([]ipAuthorization, 0)
	for rows.Next() {
		var item ipAuthorization
		if err := rows.Scan(&item.ID, &item.IP, &item.UserID, &item.SubscriptionID, &item.UsedBytes); err != nil {
			respond(w, http.StatusServiceUnavailable, map[string]string{"error": "authorizations unavailable"})
			return
		}
		items = append(items, item)
	}
	if rows.Err() != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "authorizations unavailable"})
		return
	}
	var next string
	if len(items) > 100 {
		items = items[:100]
		next = items[99].ID.String()
	}
	respond(w, http.StatusOK, map[string]any{"items": items, "next": next})
}

func (h *Handler) AdminRevokeIP(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "authorizationID"))
	if err != nil {
		respond(w, http.StatusBadRequest, map[string]string{"error": "invalid authorization"})
		return
	}
	tag, err := h.Store.DB.Exec(r.Context(), `UPDATE proxy_credentials SET revoked_at=now()
		WHERE id=$1 AND entitlement_id IS NOT NULL AND revoked_at IS NULL`, id)
	if err != nil || tag.RowsAffected() != 1 {
		respond(w, http.StatusConflict, map[string]string{"error": "authorization unavailable"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
