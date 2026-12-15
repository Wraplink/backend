package proxycredentials

import (
	"backend/internal/requestcontext"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var customName = regexp.MustCompile(`^[a-zA-Z0-9._-]{3,32}$`)

func validCustom(name, secret string) bool {
	_, err := uuid.Parse(name)
	return err != nil && customName.MatchString(name) &&
		utf8.ValidString(secret) && utf8.RuneCountInString(secret) >= 12 && len(secret) <= 72 &&
		strings.TrimSpace(secret) != "" && !strings.ContainsAny(secret, "\x00\r\n")
}

// SaveCustom replaces only this account's password credential. The transaction
// rolls back the previous revocation if another account owns the requested name.
func (h *Handler) SaveCustom(w http.ResponseWriter, r *http.Request) {
	user, ok := requestcontext.UserID(r.Context())
	if !ok {
		respond(w, 401, map[string]string{"error": "authentication required"})
		return
	}
	var input struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF || !validCustom(input.Username, input.Password) {
		respond(w, 400, map[string]string{"error": "invalid proxy credentials"})
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err == nil {
		_, err = h.Store.rotate(r.Context(), user, input.Username, string(hash))
	}
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "proxy_active_custom_username_idx" {
			respond(w, 409, map[string]string{"error": "proxy username unavailable"})
			return
		}
		respond(w, 500, map[string]string{"error": "could not save proxy credentials"})
		return
	}
	respond(w, 200, map[string]string{"username": input.Username})
}

func (s Store) validateCustom(ctx context.Context, name, secret string) (Grant, error) {
	if !validCustom(name, secret) {
		return Grant{}, errors.New("invalid credentials")
	}
	var id, user uuid.UUID
	var hash string
	err := s.DB.QueryRow(ctx, `SELECT c.id,c.user_id,c.custom_password_hash
 FROM proxy_credentials c JOIN users u ON u.id=c.user_id
 WHERE lower(c.custom_username COLLATE "C")=$1 AND c.custom_username IS NOT NULL
 AND c.entitlement_id IS NULL AND c.revoked_at IS NULL AND u.account_status='active'`,
		strings.ToLower(name)).Scan(&id, &user, &hash)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(hash), []byte(secret)) != nil {
		return Grant{}, errors.New("invalid credentials")
	}
	return s.validateCredential(ctx, id, user)
}
