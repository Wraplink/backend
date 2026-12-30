package proxycredentials

import (
	"context"
	"net/netip"

	"github.com/google/uuid"
)

func (s Store) validateIP(ctx context.Context, node string, ip netip.Addr, listener string) (Grant, error) {
	var id, user uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT a.id,a.user_id FROM active_proxy_ip_authorizations a
		JOIN proxy_credentials c ON c.id=a.id AND c.proxy_node_id=$2 AND c.proxy_protocol=$3 WHERE a.client_ip=$1::inet AND EXISTS (SELECT 1 FROM ready_proxy_ip_nodes WHERE id=$2)`, ip.String(), node, listener).Scan(&id, &user)
	if err != nil {
		return Grant{}, err
	}
	return s.validateCredential(ctx, id, user)
}
