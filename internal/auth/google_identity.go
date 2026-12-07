package auth

import (
	"backend/internal/legal"
	"backend/internal/user"
	"context"
 "os"
 "backend/internal/emailnotifications"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

var errGoogleRegistrationRequired = errors.New("Google registration required")

type googleProfile struct {
	Subject       string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
}

func (h *GoogleAuthHandler) account(ctx context.Context, profile googleProfile, flow googleFlow, req LoginRequest) (*LoginUser, error) {
	if profile.Subject == "" || len(profile.Subject) > 255 || !profile.EmailVerified {
		return nil, ErrInvalidCredentials
	}

	const lookup = `
		SELECT u.id, u.email, u.full_name, u.email_verified, u.account_status, u.locked_until
		FROM google_identities g JOIN users u ON u.id = g.user_id
		WHERE g.subject = $1
	`
	var account LoginUser
	err := h.db.QueryRow(ctx, lookup, profile.Subject).Scan(
		&account.ID, &account.Email, &account.FullName, &account.EmailVerified,
		&account.AccountStatus, &account.LockedUntil,
	)
	if err == nil {
		if account.AccountStatus != "active" || !account.EmailVerified || isLocked(&account) {
			return nil, ErrInvalidCredentials
		}
		return &account, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	account.Email = user.NormalizeEmail(profile.Email)
	if validateEmail(account.Email) != nil {
		return nil, ErrInvalidRegistration
	}
	if !flow.Register {
		var exists bool
		if err := h.db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = $1)`, account.Email).Scan(&exists); err != nil {
			return nil, err
		}
		if exists {
			return nil, ErrInvalidCredentials
		}
		return nil, errGoogleRegistrationRequired
	}
	if flow.TermsVersion != legal.CurrentTermsVersion || flow.PrivacyVersion != legal.CurrentPrivacyVersion {
		return nil, ErrInvalidRegistration
	}
	account.FullName = strings.TrimSpace(profile.Name)
	if validateFullName(account.FullName) != nil {
		return nil, ErrInvalidRegistration
	}

	tx, err := h.db.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	err = tx.QueryRow(ctx, `
		INSERT INTO users (email, full_name, account_status, email_verified, last_login_ip)
		VALUES ($1, $2, 'active', true, $3)
		RETURNING id
	`, account.Email, account.FullName, req.IPAddress).Scan(&account.ID)
	if err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `INSERT INTO google_identities (subject, user_id) VALUES ($1, $2)`, profile.Subject, account.ID); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO legal_acceptances (user_id, terms_version, privacy_version, marketing_consent, ip_address)
		VALUES ($1, $2, $3, $4, $5)
	`, account.ID, flow.TermsVersion, flow.PrivacyVersion, flow.MarketingConsent, req.IPAddress); err != nil {
		return nil, err
	}
	if _, err = tx.Exec(ctx, `
		INSERT INTO security_events (user_id, event_type, ip_address, user_agent)
		VALUES ($1, 'ACCOUNT_REGISTERED', $2, $3)
	`, account.ID, req.IPAddress, req.UserAgent); err != nil {
		return nil, err
	}
	if os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")=="true"{
 if _,err:=emailnotifications.EnqueueTx(ctx,tx,account.ID,"ACCOUNT_REGISTERED",account.ID.String(),map[string]any{});err!=nil{return nil,err}
 }
 if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return &account, nil
}
