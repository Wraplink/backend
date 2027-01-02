package proxycredentials

import (
	"context"
	"github.com/jackc/pgx/v5"
)

// Offer queued sessions only to a live, authenticated poller in the original
// region. A new binding still requires the normal session-only acknowledgement.
func (s Store) recoverBindings(ctx context.Context, node string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var slots int
	err = tx.QueryRow(ctx, `SELECT h.proxy_capacity FROM network_agent_health h
 WHERE h.id=$1 AND NOT h.proxy_disabled AND network_node_synced('proxy',h.id) AND h.proxy_capacity>0
 AND h.status='online' AND h.last_seen_at>now()-interval '45 seconds' FOR UPDATE`, node).Scan(&slots)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	// Expired, unacknowledged recovery attempts must never block a later poll.
	if _, err = tx.Exec(ctx, `UPDATE proxy_credentials c SET revoked_at=now() FROM network_proxy_recovery q
 WHERE q.entitlement_id=c.entitlement_id AND c.revoked_at IS NULL AND c.applied_at IS NULL
 AND c.created_at<=clock_timestamp()-interval '6 seconds'`); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `WITH candidates AS (
 SELECT q.entitlement_id,q.protocol,e.user_id FROM network_proxy_recovery q
 JOIN network_entitlements e ON e.id=q.entitlement_id AND e.status='active' AND network_live(e.last_activity_at)
 JOIN user_connection_modes m ON m.user_id=e.user_id AND m.mode='proxy'
 JOIN users u ON u.id=e.user_id AND u.account_status='active'
 JOIN user_subscriptions s ON s.id=e.subscription_id AND s.status='active' AND now()>=s.starts_at AND now()<s.expires_at AND (s.unlimited_bandwidth OR s.used_bytes<s.data_limit_bytes)
 JOIN network_agent_health h ON h.region=q.region AND h.id=$1
 JOIN proxy_node_endpoints p ON p.node_id=h.id
 WHERE CASE q.protocol WHEN 'http' THEN h.proxy_http_port>0 AND p.http_port=h.proxy_http_port AND p.public_ipv4 IS NOT NULL
 WHEN 'plain' THEN p.public_ipv4 IS NOT NULL AND h.proxy_socks5_port>0 AND h.proxy_socks5_port NOT IN(p.http_port,p.https_port,p.socks_port)
 WHEN 'https' THEN p.https_port>0 WHEN 'tls' THEN p.socks_port>0 ELSE false END
 AND NOT EXISTS(SELECT FROM proxy_credentials c WHERE c.entitlement_id=e.id AND c.revoked_at IS NULL)
 ORDER BY q.queued_at LIMIT greatest(0,least(100,$2::bigint-(SELECT count(*) FROM proxy_credentials WHERE proxy_node_id=$1 AND revoked_at IS NULL)))
 FOR UPDATE OF q SKIP LOCKED)
 INSERT INTO proxy_credentials(id,user_id,secret_hash,entitlement_id,proxy_node_id,proxy_protocol)
 SELECT gen_random_uuid(),user_id,decode(repeat('00',32),'hex'),entitlement_id,$1,protocol FROM candidates
 ON CONFLICT DO NOTHING`, node, slots)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
