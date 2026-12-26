package payments

import (
	"backend/internal/auth"
	"backend/internal/config"
	"backend/internal/password"
	"net"
	"time"

	"backend/internal/requestcontext"
	"context"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestGrantBoundaries(t *testing.T) {
	for _, p := range sectionPermissions {
		for _, child := range expandSections([]string{p}) {
			if !slices.Contains(sectionPermissions, child) || !slices.Contains(grantSources([]string{child}), p) {
				t.Errorf("%s -> %s", p, child)
			}
		}
	}
	for _, pair := range [][2]string{{"rates_manage", "currencies_manage"}, {"payment_methods", "fees_manage"}, {"currencies_view", "rates_manage"}, {"tax_manage", "financial_reports_view"}, {"proxy_view", "sessions_view"}, {"tickets_view", "tickets_reply"}, {"network_monitor", "proxy_update"}, {"plans_save", "plans_retire"}, {"email_settings", "email_publish"}, {"dashboard_view", "users"}} {
		if slices.Contains(grantSources([]string{pair[1]}), pair[0]) {
			t.Error(pair)
		}
	}
}
func TestActionMigrationAndAuthorization(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("needs disposable postgres")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	for _, table := range []string{"admin_section_permissions", "admin_permission_events"} {
		if _, err = tx.Exec(ctx, "CREATE TEMP TABLE "+table+" (LIKE public."+table+" INCLUDING CONSTRAINTS)"); err != nil {
			t.Fatal(err)
		}
	}
	for _, migration := range []string{
		"000137_admin_actions.up", "000137_admin_actions.up", "000137_admin_actions.down", "000137_admin_actions.up",
		"000143_financial_permissions.up", "000143_financial_permissions.up", "000143_financial_permissions.down", "000143_financial_permissions.up",
	} {
		sql, err := os.ReadFile("../../migrations/" + migration + ".sql")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = tx.Exec(ctx, strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(string(sql)), "BEGIN;"), "COMMIT;")); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range sectionPermissions {
		if _, err = tx.Exec(ctx, "INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,$2)", uuid.New(), p); err != nil {
			t.Fatal(err)
		}
	}
	tx.Rollback(ctx)
	user := uuid.New()
	exec := func(sql string) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, user); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1, $1::uuid::text || '@example.invalid','Scope test','active',true)")
	defer exec("DELETE FROM users WHERE id=$1")
	h := NewHandler(NewService(NewRepository(db)))
	router := chi.NewRouter()
	router.With(h.SectionMiddleware("tickets_reply")).Post("/reply", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	router.With(h.SectionMiddleware("tax_manage")).Get("/tax", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	router.Put("/{userID}/{permission}", h.UpdateAdminPermission)
	router.Put("/{userID}", h.UpdateAdminPermission)
	router.Get("/list", h.ListAdminPermissions)
	router.Get("/me", h.AdminCapabilities)
	router.Get("/discounts", h.AdminListDiscounts)
	router.Get("/receipts", h.PendingReceipts)
	router.Post("/decision", h.ReviewReceipt)
	body := `{"enabled":true}`
	check := func(method, path string, want int) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(requestcontext.WithUserID(ctx, user))
		router.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	path := "/" + user.String() + "/tickets_reply"
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'tickets_view')")
	check("GET", "/list?scope=eligible", 403)
	check("POST", "/reply", 403)
	check("PUT", path, 403)
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'tickets_reply')")
	check("POST", "/reply", 204)
	exec("DELETE FROM admin_section_permissions WHERE user_id=$1 AND permission='tickets_reply'")
	check("POST", "/reply", 403)
	check("GET", "/receipts", 403)
	check("GET", "/discounts", 403)
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'receipts_view'),($1,'discounts_view')")
	check("GET", "/receipts", 200)
	check("GET", "/discounts", 200)
	check("POST", "/decision", 403)
	exec("INSERT INTO access_admins(user_id) VALUES($1)")
	check("POST", "/decision", 403)
	check("PUT", path, 403)
	check("POST", "/reply", 204)
	check("GET", "/tax", 403)
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'tax_manage')")
	check("GET", "/tax", 204)
	exec("DELETE FROM admin_section_permissions WHERE user_id=$1 AND permission='tax_manage'")
	target := uuid.New()
	if _, err = db.Exec(ctx, "INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'Target','active',true)", target, target.String()+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		db.Exec(ctx, "DELETE FROM admin_permission_events WHERE target_id=$1", target)
		db.Exec(ctx, "DELETE FROM users WHERE id=$1", target)
	}()
	directory := func(scope, search string, want bool) {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/list?scope="+scope+"&search="+search+"&limit=10&page=1", nil).WithContext(requestcontext.WithUserID(ctx, user))
		router.ServeHTTP(w, req)
		if w.Code != 200 || strings.Contains(w.Body.String(), target.String()) != want || strings.Contains(w.Body.String(), user.String()) {
			t.Fatalf("directory %s: %d %s", scope, w.Code, w.Body.String())
		}
	}
	directory("eligible", target.String(), true)
	directory("admins", target.String(), false)
	directory("eligible", user.String(), false)
	check("GET", "/list?scope=eligible&page=0", 400)
	check("GET", "/list?scope=bogus", 400)
	body = `{"expected":[],"assigned":["plans_view"]}`
	check("PUT", "/"+user.String(), 403)
	check("GET", "/list?userId="+target.String(), 200)
	path = "/" + target.String()
	body = `{"expected":[],"assigned":["access"]}`
	check("PUT", path, 400)
	body = `{"expected":[],"assigned":["tickets_reply","payment_review"]}`
	check("PUT", path, 403)
	body = `{"expected":[],"assigned":["wallet_decide"]}`
	check("PUT", path, 403)
	body = `{"expected":[],"assigned":["tickets_reply","plans_view"]}`
	check("PUT", path, 204)
	check("PUT", path, 409)
	directory("eligible", target.String(), false)
	directory("admins", target.String(), true)
	secret := uuid.NewString()
	hash, err := password.Hash(secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, "INSERT INTO user_credentials(user_id,password_hash) VALUES($1,$2)", target, hash); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Security: config.SecurityConfig{JWTSecret: uuid.NewString(), AccessTokenTTL: time.Minute, RefreshTokenTTL: time.Hour}}
	tokens := auth.NewTokenService(cfg)
	sessions := auth.NewSessionService(db)
	login := auth.NewLoginService(auth.NewLoginRepository(db), tokens, sessions, cfg.Security)
	session, err := login.Login(ctx, auth.LoginRequest{Email: target.String() + "@example.invalid", Password: secret, IPAddress: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	authenticated := auth.NewAuthMiddleware(tokens, sessions).Middleware(router)
	asStaff := func(method, path string, want int) string {
		t.Helper()
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+session.AccessToken)
		authenticated.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	asStaff("POST", "/reply", 204)
	asStaff("GET", "/list?scope=eligible", 403)
	asStaff("POST", "/decision", 403)
	me := asStaff("GET", "/me", 200)
	if !strings.Contains(me, "tickets_view") || strings.Contains(me, "plans_save") {
		t.Fatal(me)
	}
	body = `{"expected":["plans_view","tickets_reply"],"assigned":[]}`
	check("PUT", path, 204)
	asStaff("POST", "/reply", 403)
	if strings.Contains(asStaff("GET", "/me", 200), "dashboard_view") {
		t.Fatal("revoked session still has dashboard access")
	}
	directory("eligible", target.String(), true)
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM admin_permission_events WHERE actor_id=$1 AND target_id=$2", user, target).Scan(&count); err != nil || count != 4 {
		t.Fatalf("events %d %v", count, err)
	}

}
