package proxycredentials

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ DB *pgxpool.Pool }
type Grant struct {
	UserID         uuid.UUID `json:"user_id"`
	CredentialID   uuid.UUID `json:"credential_id"`
	SubscriptionID uuid.UUID `json:"subscription_id"`
	TunnelID       uuid.UUID `json:"tunnel_id"`
	Ticket         string    `json:"ticket,omitempty"`
	Allowed        bool      `json:"allowed"`
	ExpiresAt      time.Time `json:"expires_at"`
}

// ValidateTicket rechecks revocation, account status and the current subscription
// after the handler has authenticated the node and verified the tunnel ticket.
func (s Store) ValidateTicket(ctx context.Context, id uuid.UUID) (Grant, error) {
	var user uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT c.user_id FROM proxy_credentials c JOIN users u ON u.id=c.user_id
 WHERE c.id=$1 AND c.revoked_at IS NULL AND u.account_status='active'`, id).Scan(&user); err != nil {
		return Grant{}, err
	}
	return s.validateCredential(ctx, id, user)
}

func (s Store) validateCredential(ctx context.Context, id, user uuid.UUID) (Grant, error) {
	var g Grant
	if _, err := s.DB.Exec(ctx, "SELECT promote_user_subscription($1)", user); err != nil {
		return g, err
	}
	// Recheck credential and account after promotion.
	err := s.DB.QueryRow(ctx, `SELECT c.user_id,c.id,s.id,LEAST(s.expires_at,now()+interval '60 seconds')
 FROM proxy_credentials c JOIN users u ON u.id=c.user_id JOIN user_subscriptions s ON s.user_id=u.id
 WHERE c.id=$1 AND s.user_id=$2 AND c.revoked_at IS NULL AND u.account_status='active'
 AND (c.entitlement_id IS NOT NULL AND EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a
     WHERE a.id=c.id AND a.subscription_id=s.id))
 AND s.status='active' AND s.starts_at<=now() AND s.expires_at>now()
 AND (s.unlimited_bandwidth OR s.used_bytes<s.data_limit_bytes)
 ORDER BY s.starts_at DESC LIMIT 1`, id, user).Scan(&g.UserID, &g.CredentialID, &g.SubscriptionID, &g.ExpiresAt)
	if err != nil {
		return Grant{}, err
	}
	g.Allowed = true
	return g, nil
}
