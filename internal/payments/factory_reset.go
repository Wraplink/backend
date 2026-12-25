package payments

import (
	"backend/internal/password"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Factory reset is deliberately an allowlist of configuration settings. Never
// add arbitrary table names, TRUNCATE, or user/financial record deletion here.
type factorySetting struct {
	Key     string `json:"key"`
	Current string `json:"current"`
	Default string `json:"default"`
}

type factoryPreview struct {
	Scope           string           `json:"scope"`
	AvailableScopes []string         `json:"availableScopes"`
	Settings        []factorySetting `json:"settings"`
	Fingerprint     string           `json:"fingerprint"`
}

type factorySpec struct {
	scope, key, read, defaultValue string
}

// Defaults match migrations 039, 130, 138 and the notification schema.
var factorySpecs = []factorySpec{
	{"network", "gaming_dns_strategy", "SELECT gaming_dns_strategy FROM network_domain_policy_revision WHERE singleton", "selective"},
	{"network", "idle_enabled", "SELECT enabled::text FROM connection_lifecycle WHERE singleton", "true"},
	{"network", "idle_minutes", "SELECT minutes::text FROM connection_lifecycle WHERE singleton", "120"},
	{"payment_methods", "card", "SELECT enabled::text FROM payment_method_settings WHERE method='card'", "true"},
	{"payment_methods", "isp", "SELECT enabled::text FROM payment_method_settings WHERE method='isp'", "false"},
	{"payment_methods", "crypto", "SELECT enabled::text FROM payment_method_settings WHERE method='crypto'", "false"},
	{"email_marketing", "inactivity_days", "SELECT inactivity_days::text FROM email_notification_marketing_settings WHERE singleton", "30"},
	{"email_marketing", "purchase_days", "SELECT purchase_days::text FROM email_notification_marketing_settings WHERE singleton", "7"},
	{"email_marketing", "cooldown_days", "SELECT cooldown_days::text FROM email_notification_marketing_settings WHERE singleton", "7"},
}

var errFactoryScope = errors.New("invalid or unavailable reset scope")

func factoryFingerprint(p factoryPreview) string {
	p.Fingerprint = ""
	encoded, _ := json.Marshal(p)
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:])
}

func loadFactoryPreview(ctx context.Context, tx pgx.Tx, scope string, lock bool) (factoryPreview, error) {
	p := factoryPreview{Scope: scope, AvailableScopes: []string{"all", "network", "payment_methods"}}
	var marketing bool
	if err := tx.QueryRow(ctx, "SELECT to_regclass('email_notification_marketing_settings') IS NOT NULL").Scan(&marketing); err != nil {
		return p, err
	}
	if marketing {
		p.AvailableScopes = append(p.AvailableScopes, "email_marketing")
	}
	switch scope {
	case "all", "network", "payment_methods":
	case "email_marketing":
		if !marketing {
			return p, errFactoryScope
		}
	default:
		return p, errFactoryScope
	}
	for _, spec := range factorySpecs {
		if (spec.scope == "email_marketing" && !marketing) || (scope != "all" && scope != spec.scope) {
			continue
		}
		query := spec.read
		if lock {
			query += " FOR UPDATE"
		}
		setting := factorySetting{Key: spec.key, Default: spec.defaultValue}
		if err := tx.QueryRow(ctx, query).Scan(&setting.Current); err != nil {
			return p, err // Missing settings fail closed; do not silently reset a partial scope.
		}
		p.Settings = append(p.Settings, setting)
	}
	p.Fingerprint = factoryFingerprint(p)
	return p, nil
}

func (p factoryPreview) changed() bool {
	for _, setting := range p.Settings {
		if setting.Current != setting.Default {
			return true
		}
	}
	return false
}

// Only update the exact allowlisted rows whose preview indicated a change.
// In particular, bump the DNS policy revision so DNS-control refreshes policy.
func applyFactoryReset(ctx context.Context, tx pgx.Tx, actor uuid.UUID, p factoryPreview) error {
	for _, setting := range p.Settings {
		if setting.Current == setting.Default {
			continue
		}
		var query string
		var args []any
		switch setting.Key {
		case "gaming_dns_strategy":
			query = "UPDATE network_domain_policy_revision SET gaming_dns_strategy=DEFAULT, revision=revision+1, updated_at=now() WHERE singleton"
		case "idle_enabled":
			query = "UPDATE connection_lifecycle SET enabled=DEFAULT WHERE singleton"
		case "idle_minutes":
			query = "UPDATE connection_lifecycle SET minutes=DEFAULT WHERE singleton"
		case "card", "isp", "crypto":
			query = "UPDATE payment_method_settings SET enabled=$2, updated_at=now() WHERE method=$1"
			args = []any{setting.Key, setting.Key == "card"}
		case "inactivity_days":
			query = "UPDATE email_notification_marketing_settings SET inactivity_days=DEFAULT, updated_at=now(), updated_by=$1 WHERE singleton"
			args = []any{actor}
		case "purchase_days":
			query = "UPDATE email_notification_marketing_settings SET purchase_days=DEFAULT, updated_at=now(), updated_by=$1 WHERE singleton"
			args = []any{actor}
		case "cooldown_days":
			query = "UPDATE email_notification_marketing_settings SET cooldown_days=DEFAULT, updated_at=now(), updated_by=$1 WHERE singleton"
			args = []any{actor}
		default:
			return errFactoryScope
		}
		tag, err := tx.Exec(ctx, query, args...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("expected exactly one configuration row")
		}
	}
	return nil
}

func factoryError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errFactoryScope):
		writeJSONError(w, 400, errFactoryScope.Error())
	case errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01"):
		writeJSONError(w, 409, "configuration changed; load a new preview")
	default:
		writeJSONError(w, 500, "factory reset unavailable")
	}
}

func (h *Handler) FactoryResetPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if _, ok := h.requireAccessAdmin(w, r); !ok {
		return
	}
	scope := r.URL.Query().Get("scope")
	if scope == "" {
		scope = "all"
	}
	ctx := r.Context()
	tx, err := h.service.repository.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		factoryError(w, err)
		return
	}
	defer tx.Rollback(ctx)
	p, err := loadFactoryPreview(ctx, tx, scope, false)
	if err != nil {
		factoryError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		factoryError(w, err)
		return
	}
	writeJSON(w, 200, p)
}

type factoryResetRequest struct {
	Scope           string `json:"scope"`
	Fingerprint     string `json:"fingerprint"`
	Password        string `json:"password"`
	Confirmation    string `json:"confirmation"`
	BackupConfirmed bool   `json:"backupConfirmed"`
}

func (r factoryResetRequest) valid() bool {
	return r.Confirmation == "FACTORY RESET" && r.BackupConfirmed &&
		r.Password != "" && len(r.Password) <= 1024 && len(r.Fingerprint) == 64
}

func (h *Handler) FactoryReset(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	actor, ok := h.requireAccessAdmin(w, r)
	if !ok {
		return
	}
	var input factoryResetRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || !input.valid() {
		writeJSONError(w, 400, "preview, password, backup confirmation and FACTORY RESET are required")
		return
	}
	ctx := r.Context()
	tx, err := h.service.repository.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		factoryError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	// Recheck the live administrator role, account and password under row locks.
	// An OAuth-only account must establish a password through the normal flow.
	var hash string
	err = tx.QueryRow(ctx, `SELECT c.password_hash
		FROM user_credentials c JOIN users u ON u.id=c.user_id
		JOIN access_admins a ON a.user_id=u.id
		WHERE u.id=$1 AND u.account_status='active'
		FOR SHARE OF c,u,a`, actor).Scan(&hash)
	if errors.Is(err, pgx.ErrNoRows) {
		writeJSONError(w, 403, "active access administrator with password required")
		return
	}
	if err != nil {
		factoryError(w, err)
		return
	}
	if !password.Verify(input.Password, hash) {
		writeJSONError(w, 403, "password verification failed")
		return
	}

	before, err := loadFactoryPreview(ctx, tx, input.Scope, true)
	if err != nil {
		factoryError(w, err)
		return
	}
	if before.Fingerprint != input.Fingerprint {
		writeJSONError(w, 409, "configuration changed; load a new preview")
		return
	}
	if !before.changed() {
		writeJSON(w, 200, map[string]any{"changed": false})
		return
	}
	// The recovery snapshot and the reset are committed together or not at all.
	// No credentials, payment transactions or user data are copied in the audit.
	if err := applyFactoryReset(ctx, tx, actor, before); err != nil {
		factoryError(w, err)
		return
	}
	after, err := loadFactoryPreview(ctx, tx, input.Scope, false)
	if err != nil {
		factoryError(w, err)
		return
	}
	if after.changed() {
		factoryError(w, errors.New("defaults did not match"))
		return
	}
	beforeJSON, _ := json.Marshal(before.Settings)
	afterJSON, _ := json.Marshal(after.Settings)
	var id uuid.UUID
	err = tx.QueryRow(ctx, `INSERT INTO factory_reset_audit(actor_id,scope,settings_before,settings_after)
		VALUES($1,$2,$3::jsonb,$4::jsonb) RETURNING id`, actor, before.Scope, string(beforeJSON), string(afterJSON)).Scan(&id)
	if err != nil {
		factoryError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		factoryError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"changed": true, "auditId": id})
}
