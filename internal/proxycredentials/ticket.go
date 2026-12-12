package proxycredentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"

	"github.com/google/uuid"
)

func ticketSecret() (string, [32]byte, error) {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return "", [32]byte{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	return token, sha256.Sum256([]byte(token)), nil
}

func (s Store) issueTicket(ctx context.Context, node string, g Grant) (Grant, error) {
	token, hash, err := ticketSecret()
	if err != nil {
		return Grant{}, err
	}
	g.TunnelID, err = uuid.NewRandom()
	if err != nil {
		return Grant{}, err
	}
	// Bound cleanup work per authentication. Expired tickets cannot be used
	// even when an expired row has yet to be collected.
	if _, err := s.DB.Exec(ctx, `DELETE FROM proxy_tunnel_tickets WHERE tunnel_id IN
		(SELECT tunnel_id FROM proxy_tunnel_tickets WHERE expires_at <= now() ORDER BY expires_at LIMIT 32)`); err != nil {
		return Grant{}, err
	}
	tag, err := s.DB.Exec(ctx, `INSERT INTO proxy_tunnel_tickets
		(tunnel_id,node_id,credential_id,subscription_id,secret_hash,expires_at)
		SELECT $1,$2,$3,$4,$5,$6
	WHERE NOT EXISTS (SELECT 1 FROM network_agent_health n WHERE n.id=$2 AND n.proxy_disabled)`, g.TunnelID, node, g.CredentialID, g.SubscriptionID, hash[:], g.ExpiresAt)
	if err != nil {
		return Grant{}, err
	}
	if tag.RowsAffected() != 1 {
		return Grant{}, errors.New("proxy node disabled")
	}
	g.Ticket = token
	return g, nil
}

func (s Store) checkTicket(ctx context.Context, node string, tunnel uuid.UUID, token string) (Grant, error) {
	if tunnel == uuid.Nil || len(token) != 43 {
		return Grant{}, errors.New("invalid tunnel ticket")
	}
	hash := sha256.Sum256([]byte(token))
	var credential, subscription uuid.UUID
	err := s.DB.QueryRow(ctx, `SELECT t.credential_id,t.subscription_id FROM proxy_tunnel_tickets t JOIN proxy_credentials c ON c.id=t.credential_id
		WHERE (c.entitlement_id IS NULL OR EXISTS (SELECT 1 FROM ready_proxy_ip_nodes WHERE id=t.node_id))
		AND NOT EXISTS (
            SELECT FROM network_sessions own
            WHERE c.entitlement_id IS NULL AND own.agent_id=t.node_id
              AND own.agent_session_id=t.tunnel_id::text
              AND NOT network_live((SELECT max(peer.last_activity_at)
                  FROM network_sessions peer
                  WHERE peer.proxy_credential_id=c.id AND peer.subscription_id=t.subscription_id
                    AND peer.client_ip=own.client_ip AND (peer.state='online' OR peer.last_activity_at>=own.connected_at))))
        AND NOT EXISTS (SELECT 1 FROM network_agent_health n WHERE n.id=t.node_id AND n.proxy_disabled)
		AND t.tunnel_id=$1 AND t.node_id=$2 AND t.secret_hash=$3 AND t.expires_at>clock_timestamp()`,
		tunnel, node, hash[:]).Scan(&credential, &subscription)
	if err != nil {
		return Grant{}, err
	}
	g, err := s.ValidateTicket(ctx, credential)
	if err != nil || g.SubscriptionID != subscription {
		return Grant{}, errors.New("tunnel subscription unavailable")
	}
	g.TunnelID = tunnel
	return g, nil
}

func (s Store) renewTicket(ctx context.Context, node string, tunnel uuid.UUID, previous string) (Grant, error) {
	g, err := s.checkTicket(ctx, node, tunnel, previous)
	if err != nil {
		return Grant{}, err
	}
	next, nextHash, err := ticketSecret()
	if err != nil {
		return Grant{}, err
	}
	oldHash := sha256.Sum256([]byte(previous))
	tag, err := s.DB.Exec(ctx, `UPDATE proxy_tunnel_tickets SET secret_hash=$4,expires_at=$5
		WHERE tunnel_id=$1 AND node_id=$2 AND secret_hash=$3 AND expires_at>clock_timestamp()`,
		tunnel, node, oldHash[:], nextHash[:], g.ExpiresAt)
	if err != nil {
		return Grant{}, err
	}
	if tag.RowsAffected() != 1 {
		return Grant{}, errors.New("tunnel ticket already used or expired")
	}
	g.Ticket = next
	return g, nil
}
