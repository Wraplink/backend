package payments

import (
	"backend/internal/password"
	"backend/internal/requestcontext"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFactoryResetConfirmation(t *testing.T) {
	good := factoryResetRequest{Scope: "all", Fingerprint: strings.Repeat("a", 64), Password: "test-password", Confirmation: "FACTORY RESET", BackupConfirmed: true}
	if !good.valid() {
		t.Fatal("valid confirmation rejected")
	}
	for _, mutate := range []func(*factoryResetRequest){
		func(r *factoryResetRequest) { r.BackupConfirmed = false },
		func(r *factoryResetRequest) { r.Confirmation = "factory reset" },
		func(r *factoryResetRequest) { r.Password = "" },
		func(r *factoryResetRequest) { r.Fingerprint = "" },
	} {
		bad := good
		mutate(&bad)
		if bad.valid() {
			t.Errorf("incomplete confirmation accepted: %#v", bad)
		}
	}
}

func TestFactoryResetFingerprint(t *testing.T) {
	p := factoryPreview{Scope: "network", Settings: []factorySetting{{Key: "idle_minutes", Current: "60", Default: "120"}}}
	if !p.changed() {
		t.Fatal("expected a changed setting")
	}
	p.Fingerprint = factoryFingerprint(p)
	if factoryFingerprint(p) != p.Fingerprint {
		t.Fatal("fingerprint must be stable")
	}
	p.Settings[0].Current = "120"
	if p.changed() || factoryFingerprint(p) == p.Fingerprint {
		t.Fatal("stale preview accepted")
	}
}

// Use a unique schema with the real migrated table constraints/defaults. Other
// packages run DB integration tests concurrently and must never see our changes.
func TestFactoryResetPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("needs disposable migrated postgres")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := "factory_reset_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"users", "user_credentials", "access_admins", "network_domain_policy_revision", "connection_lifecycle", "payment_method_settings", "factory_reset_audit"} {
		exec("CREATE TABLE " + table + " (LIKE public." + table + " INCLUDING ALL)")
	}
	exec("INSERT INTO network_domain_policy_revision(singleton,gaming_dns_strategy,revision) VALUES(true,'hijack_all',42)")
	exec("INSERT INTO connection_lifecycle(singleton,enabled,minutes) VALUES(true,false,17)")
	exec("INSERT INTO payment_method_settings(method,enabled) VALUES('card',false),('isp',false),('crypto',false)")
	exec(`CREATE TABLE email_notification_marketing_settings (
		singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
		inactivity_days integer NOT NULL DEFAULT 30, purchase_days integer NOT NULL DEFAULT 7,
		cooldown_days integer NOT NULL DEFAULT 7, updated_at timestamptz NOT NULL DEFAULT now(), updated_by uuid)`)
	exec("INSERT INTO email_notification_marketing_settings(inactivity_days,purchase_days,cooldown_days) VALUES(90,14,20)")
	actor, other := uuid.New(), uuid.New()
	for _, id := range []uuid.UUID{actor, other} {
		exec("INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'Reset test','active',true)", id, id.String()+"@example.invalid")
	}
	hash, err := password.Hash("test-password")
	if err != nil {
		t.Fatal(err)
	}
	exec("INSERT INTO user_credentials(user_id,password_hash) VALUES($1,$2)", actor, hash)
	exec("INSERT INTO access_admins(user_id) VALUES($1)", actor)
	h := NewHandler(NewService(NewRepository(db)))
	call := func(user uuid.UUID, method, path string, body *factoryResetRequest, want int) *httptest.ResponseRecorder {
		t.Helper()
		jsonBody := ""
		if body != nil {
			encoded, _ := json.Marshal(body)
			jsonBody = string(encoded)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(jsonBody))
		if user != uuid.Nil {
			req = req.WithContext(requestcontext.WithUserID(req.Context(), user))
		}
		w := httptest.NewRecorder()
		if method == http.MethodGet {
			h.FactoryResetPreview(w, req)
		} else {
			h.FactoryReset(w, req)
		}
		if w.Code != want {
			t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
		}
		return w
	}
	preview := func(scope string) factoryPreview {
		t.Helper()
		w := call(actor, http.MethodGet, "/factory-reset?scope="+scope, nil, 200)
		var p factoryPreview
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		return p
	}
	request := func(p factoryPreview) factoryResetRequest {
		return factoryResetRequest{Scope: p.Scope, Fingerprint: p.Fingerprint, Password: "test-password", Confirmation: "FACTORY RESET", BackupConfirmed: true}
	}

	call(uuid.Nil, http.MethodGet, "/factory-reset", nil, 401)
	call(other, http.MethodGet, "/factory-reset", nil, 403)
	call(actor, http.MethodGet, "/factory-reset?scope=users", nil, 400)
	p := preview("network")
	if len(p.Settings) != 3 || !p.changed() {
		t.Fatalf("unexpected preview: %+v", p)
	}
	body := request(p)
	call(other, http.MethodPost, "/factory-reset", &body, 403)
	bad := body
	bad.Password = "incorrect"
	call(actor, http.MethodPost, "/factory-reset", &bad, 403)
	bad = body
	bad.BackupConfirmed = false
	call(actor, http.MethodPost, "/factory-reset", &bad, 400)
	exec("UPDATE connection_lifecycle SET minutes=18")
	call(actor, http.MethodPost, "/factory-reset", &body, 409)
	body = request(preview("network"))
	// Force audit write failure: no setting, revision, or partial reset may commit.
	exec("ALTER TABLE factory_reset_audit ADD CONSTRAINT force_failure CHECK(false)")
	call(actor, http.MethodPost, "/factory-reset", &body, 500)
	if actual := preview("network"); actual.Fingerprint != body.Fingerprint {
		t.Fatal("failed audit left partial reset")
	}
	exec("ALTER TABLE factory_reset_audit DROP CONSTRAINT force_failure")
	w := call(actor, http.MethodPost, "/factory-reset", &body, 200)
	var result struct {
		Changed bool
		AuditID uuid.UUID
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || !result.Changed || result.AuditID == uuid.Nil {
		t.Fatalf("missing audit result: %s", w.Body)
	}
	if preview("network").changed() {
		t.Fatal("network defaults not restored")
	}
	if !preview("payment_methods").changed() || !preview("email_marketing").changed() {
		t.Fatal("reset crossed scope")
	}
	var revision int64
	if err := db.QueryRow(ctx, "SELECT revision FROM network_domain_policy_revision").Scan(&revision); err != nil || revision != 43 {
		t.Fatalf("DNS revision: %d %v", revision, err)
	}
	var beforeRaw, afterRaw []byte
	if err := db.QueryRow(ctx, "SELECT settings_before,settings_after FROM factory_reset_audit WHERE id=$1 AND actor_id=$2", result.AuditID, actor).Scan(&beforeRaw, &afterRaw); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(beforeRaw), "hijack_all") || !strings.Contains(string(afterRaw), "selective") {
		t.Fatal("incorrect audit snapshot")
	}
	body = request(preview("all"))
	call(actor, http.MethodPost, "/factory-reset", &body, 200)
	if preview("all").changed() {
		t.Fatal("all supported defaults not restored")
	}
	body = request(preview("all"))
	call(actor, http.MethodPost, "/factory-reset", &body, 200)
	var auditCount, users, admins int
	if err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM factory_reset_audit),(SELECT count(*) FROM users),(SELECT count(*) FROM access_admins)").Scan(&auditCount, &users, &admins); err != nil {
		t.Fatal(err)
	}
	if auditCount != 2 || users != 2 || admins != 1 {
		t.Fatalf("unexpected counts audit=%d users=%d admins=%d", auditCount, users, admins)
	}
	exec("DROP TABLE email_notification_marketing_settings")
	if len(preview("all").Settings) != 6 {
		t.Fatal("optional notification schema was not respected")
	}
	call(actor, http.MethodGet, "/factory-reset?scope=email_marketing", nil, 400)
}
