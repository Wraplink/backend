package proxycredentials

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct{ DB *pgxpool.Pool }
type Credential struct {
	ID       uuid.UUID `json:"username"`
	Password string    `json:"password"`
}
type Grant struct {
	UserID         uuid.UUID `json:"user_id"`
	CredentialID   uuid.UUID `json:"credential_id"`
	SubscriptionID uuid.UUID `json:"subscription_id"`
	TunnelID       uuid.UUID `json:"tunnel_id"`
	Ticket         string    `json:"ticket,omitempty"`
	Allowed        bool      `json:"allowed"`
	ExpiresAt      time.Time `json:"expires_at"`
}

func (s Store) Rotate(ctx context.Context, user uuid.UUID) (Credential, error) {
	return s.rotate(ctx, user, "", "")
}

func (s Store) rotate(ctx context.Context, user uuid.UUID, username, encoded string) (Credential, error) {
	var c Credential
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return c, err
	}
	password := base64.RawURLEncoding.EncodeToString(secret[:])
	hash := sha256.Sum256([]byte(password))
	id, err := uuid.NewRandom()
	if err != nil {
		return c, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return c, err
	}
	defer tx.Rollback(ctx)
	var status string
	if err := tx.QueryRow(ctx, "SELECT account_status FROM users WHERE id=$1 FOR UPDATE", user).Scan(&status); err != nil {
		return c, err
	}
	if status != "active" {
		return c, errors.New("inactive account")
	}
	if _, err := tx.Exec(ctx, "UPDATE proxy_credentials SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL AND entitlement_id IS NULL", user); err != nil {
		return c, err
	}
	if _, err := tx.Exec(ctx, "INSERT INTO proxy_credentials(id,user_id,secret_hash) VALUES($1,$2,$3)", id, user, hash[:]); err != nil {
		return c, err
	}
	if username != "" {
		// Keep the internal UUID for tickets and accounting. Never issue the
		// random secret used to populate the legacy non-null hash column.
		password = ""
		if _, err := tx.Exec(ctx, "UPDATE proxy_credentials SET custom_username=$2,custom_password_hash=$3 WHERE id=$1", id, username, encoded); err != nil {
			return c, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return c, err
	}
	return Credential{ID: id, Password: password}, nil
}
func (s Store) Revoke(ctx context.Context, user uuid.UUID) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", user).Scan(&id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, "UPDATE proxy_credentials SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL AND entitlement_id IS NULL", user); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s Store) Validate(ctx context.Context, username, password string) (Grant, error) {
	var g Grant
	id, err := uuid.Parse(username)
	if err != nil {
		return s.validateCustom(ctx, username, password)
	}
	if len(password) != 43 {
		return g, errors.New("invalid credentials")
	}
	hash := sha256.Sum256([]byte(password))
	// Authenticate before invoking subscription promotion.
	var user uuid.UUID
	if err := s.DB.QueryRow(ctx, `SELECT c.user_id FROM proxy_credentials c JOIN users u ON u.id=c.user_id
 WHERE c.id=$1 AND c.secret_hash=$2 AND c.entitlement_id IS NULL AND c.revoked_at IS NULL AND u.account_status='active'`, id, hash[:]).Scan(&user); err != nil {
		return g, err
	}
	return s.validateCredential(ctx, id, user)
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
 AND (c.entitlement_id IS NULL OR EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a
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
