package mailcenter

import (
	"backend/internal/requestcontext"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"strings"
)

type Handler struct {
	db   *pgxpool.Pool
	key  cipher.AEAD
	host string
}

func New(db *pgxpool.Pool) *Handler {
	k, e := hex.DecodeString(os.Getenv("MAIL_CENTER_KEY"))
	host := os.Getenv("MAIL_TLS_NAME")
	if os.Getenv("MAIL_CENTER_ENABLED") != "true" || e != nil || len(k) != 32 || host == "" {
		return nil
	}
	b, _ := aes.NewCipher(k)
	key, _ := cipher.NewGCM(b)
	return &Handler{db, key, host}
}
func (h *Handler) Routes(r chi.Router, manage, del func(http.Handler) http.Handler) {
	r.Get("/accounts", h.list(false))
	r.With(del).Post("/purge", h.operation("purge"))
	r.With(manage).Get("/domains", h.domains)
	r.With(manage).Post("/domains", h.domains)
	r.Get("/usage", h.usage)
 r.Get("/unread", h.unread)
	r.With(manage).Post("/administrators", h.administrators)
	r.With(manage).Get("/manage", h.list(true))
	r.With(manage).Post("/manage", h.save)
	r.With(manage, del).Delete("/manage", h.save)
	for _, op := range []string{"messages", "read", "action", "send", "draft"} {
		r.Post("/"+op, h.operation(op))
	}
}
func respond(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}
func fail(w http.ResponseWriter) { http.Error(w, "mail operation failed", 400) }
func (h *Handler) list(all bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		actor, _ := requestcontext.UserID(ctx)
		var data json.RawMessage
		err := h.db.QueryRow(ctx, `SELECT coalesce(json_agg(json_build_object('id',a.id,'address',a.address,'name',display_name,'signature',signature,'quota',quota_bytes,'forward',coalesce(forward_to,''),'enabled',a.enabled,'canSend',coalesce(g.can_send,false),
 'aliases',ARRAY(SELECT address FROM mail_aliases WHERE account_id=a.id),
 'grants',CASE WHEN $2 THEN (SELECT coalesce(json_agg(json_build_object('user',mg.user_id,'send',mg.can_send,'name',u.full_name,'email',u.email) ORDER BY u.full_name,u.id),'[]') FROM mail_grants mg JOIN users u ON u.id=mg.user_id WHERE mg.account_id=a.id) END) ORDER BY a.address),'[]')
 FROM mail_accounts a JOIN mail_domains d ON d.name=a.domain LEFT JOIN mail_grants g ON g.account_id=a.id AND g.user_id=$1
 WHERE deleted_at IS NULL AND ($2 OR (a.enabled AND d.enabled AND g.user_id IS NOT NULL))`, actor, all).Scan(&data)
		if err != nil {
			fail(w)
			return
		}
		respond(w, data)
	}
}

var addressRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._+-]{0,63}@[a-z0-9][a-z0-9.-]*[.][a-z]{2,}$`)

type account struct {
	ID, Address, Name, Signature, Confirm, Forward string
	Rotate                                         bool
	Quota                                          int64
	Enabled                                        bool
	Aliases                                        []string
	Grants                                         []struct {
		User string
		Send bool
	}
}

func (h *Handler) save(w http.ResponseWriter, r *http.Request) {
	var a account
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&a); err != nil {
		var bad *json.UnmarshalTypeError
		if errors.As(err, &bad) && strings.EqualFold(bad.Field, "quota") {
			invalidField(w, "invalid_quota")
		} else {
			invalidField(w, "invalid_request")
		}
		return
	}
	if r.Method != "DELETE" {
		if code := h.validate(&a); code != "" {
			invalidField(w, code)
			return
		}
	}
	ctx := r.Context()
	actor, _ := requestcontext.UserID(ctx)
	tx, e := h.db.Begin(ctx)
	if e != nil {
		fail(w)
		return
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "LOCK TABLE mail_accounts,mail_aliases IN SHARE ROW EXCLUSIVE MODE"); e != nil {
		fail(w)
		return
	}
	action := "update"
	if r.Method == "DELETE" {
		if a.Confirm != a.Address || !addressRE.MatchString(a.Address) {
			invalidField(w, "confirmation")
			return
		}
		action = "retire"
		e = tx.QueryRow(ctx, "UPDATE mail_accounts SET enabled=false,deleted_at=now() WHERE id=$1 AND address=$2 AND deleted_at IS NULL RETURNING id::text", a.ID, a.Address).Scan(&a.ID)
	} else {
		if a.ID == "" {
			action = "create"
			domain := strings.Split(a.Address, "@")[1]
			if _, e = tx.Exec(ctx, "INSERT INTO mail_domains(name) VALUES($1) ON CONFLICT DO NOTHING", domain); e != nil {
				fail(w)
				return
			}
			hash, encrypted := h.credentials(a.Address)
			e = tx.QueryRow(ctx, `INSERT INTO mail_accounts(address,display_name,signature,quota_bytes,enabled,password_hash,secret)
 SELECT $1,$2,$3,$4,$5,$6,$7 WHERE NOT EXISTS(SELECT FROM mail_aliases WHERE address=$1) RETURNING id::text`, a.Address, a.Name, a.Signature, a.Quota, a.Enabled, hash, encrypted).Scan(&a.ID)
		} else {
			e = tx.QueryRow(ctx, `UPDATE mail_accounts SET display_name=$3,signature=$4,quota_bytes=$5,enabled=$6 WHERE id=$1 AND address=$2 AND deleted_at IS NULL RETURNING id::text`, a.ID, a.Address, a.Name, a.Signature, a.Quota, a.Enabled).Scan(&a.ID)
		}
		if e != nil {
			var pgerr *pgconn.PgError
			if errors.Is(e, pgx.ErrNoRows) || errors.As(e, &pgerr) && pgerr.Code == "23505" {
				if action == "create" {
					invalidField(w, "address_taken")
				} else {
					invalidField(w, "missing_account")
				}
			} else {
				fail(w)
			}
			return
		}
		for _, g := range a.Grants {
			var valid bool
			e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM users u WHERE u.id=$1 AND `+eligibleAdmin+`)
 OR EXISTS(SELECT FROM mail_grants WHERE user_id=$1 AND account_id=$2 AND (can_send OR NOT $3))`, g.User, a.ID, g.Send).Scan(&valid)
			if e != nil {
				fail(w)
				return
			}
			if !valid {
				invalidField(w, "invalid_admin")
				return
			}
		}
		if a.Forward != "" {
			var ok bool
			e = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM mail_accounts WHERE address=$2 AND forward_to=$1) OR EXISTS(SELECT FROM mail_accounts a JOIN mail_domains d ON d.name=a.domain WHERE a.address=$1 AND a.forward_to IS NULL AND a.deleted_at IS NULL AND a.enabled AND d.enabled)
 AND NOT EXISTS(SELECT FROM mail_accounts WHERE forward_to=$2 AND deleted_at IS NULL)`, a.Forward, a.Address).Scan(&ok)
			if e != nil || !ok {
				invalidField(w, "invalid_forward")
				return
			}
		}
		if _, e = tx.Exec(ctx, "UPDATE mail_accounts SET forward_to=nullif($1,'') WHERE id=$2", a.Forward, a.ID); e != nil {
			fail(w)
			return
		}
		if a.Rotate && action == "update" {
			action = "rotate"
			hash, secret := h.credentials(a.Address)
			if _, e = tx.Exec(ctx, "UPDATE mail_accounts SET password_hash=$1,secret=$2 WHERE id=$3", hash, secret, a.ID); e != nil {
				fail(w)
				return
			}
		}
		for _, q := range []string{"DELETE FROM mail_aliases WHERE account_id=$1", "DELETE FROM mail_grants WHERE account_id=$1"} {
			if _, e = tx.Exec(ctx, q, a.ID); e != nil {
				fail(w)
				return
			}
		}
		for _, alias := range a.Aliases {
			tag, err := tx.Exec(ctx, `INSERT INTO mail_aliases(address,account_id) SELECT $1,$2 WHERE NOT EXISTS(SELECT FROM mail_accounts WHERE address=$1)`, alias, a.ID)
			if err != nil || tag.RowsAffected() != 1 {
				invalidField(w, "alias_unavailable")
				return
			}
		}
		for _, g := range a.Grants {
			if _, e = tx.Exec(ctx, "INSERT INTO mail_grants(user_id,account_id,can_send) VALUES($1,$2,$3)", g.User, a.ID, g.Send); e != nil {
				fail(w)
				return
			}
		}
	}
	if e != nil {
		fail(w)
		return
	}
	if _, e = tx.Exec(ctx, "INSERT INTO mail_audit(actor,account_id,action) VALUES($1,$2,$3)", actor, a.ID, action); e != nil || tx.Commit(ctx) != nil {
		fail(w)
		return
	}
	respond(w, map[string]string{"id": a.ID})
}
func random(n int) []byte { v := make([]byte, n); rand.Read(v); return v }

func (h *Handler) credentials(address string) (string, []byte) {
	pw := []byte(hex.EncodeToString(random(32)))
	nonce := random(h.key.NonceSize())
	encrypted := h.key.Seal(nonce, nonce, pw, []byte(address))
	hash := sha512.Sum512(pw)
	return "{SHA512}" + base64.StdEncoding.EncodeToString(hash[:]), encrypted
}
func (h *Handler) allowed(address string) bool {
	if sender, err := mail.ParseAddress(os.Getenv("SMTP_FROM")); err == nil && strings.EqualFold(sender.Address, address) {
		return false
	}
	for _, d := range strings.Split(os.Getenv("MAIL_DOMAINS"), ",") {
		if d != "" && strings.HasSuffix(address, "@"+d) {
			return true
		}
	}
	return false
}
func (h *Handler) domains(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.Method == "POST" {
		var q struct {
			Name    string
			Enabled bool
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&q) != nil || !h.allowed("x@"+q.Name) {
			fail(w)
			return
		}
		actor, _ := requestcontext.UserID(ctx)
		_, e := h.db.Exec(ctx, `WITH changed AS (INSERT INTO mail_domains(name,enabled) VALUES($1,$2) ON CONFLICT(name) DO UPDATE SET enabled=excluded.enabled RETURNING name)
 INSERT INTO mail_audit(actor,action) SELECT $3,'domain:'||name||':'||$2::boolean::text FROM changed`, q.Name, q.Enabled, actor)
		if e != nil {
			fail(w)
			return
		}
	}
	var data json.RawMessage
	if h.db.QueryRow(ctx, `SELECT coalesce(json_object_agg(name,enabled),'{}') FROM mail_domains`).Scan(&data) != nil {
		fail(w)
		return
	}
	respond(w, map[string]any{"configured": strings.Split(os.Getenv("MAIL_DOMAINS"), ","), "active": data})
}
