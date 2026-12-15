package proxycredentials

import (
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCustomCredentialValidation(t *testing.T) {
	for _, name := range []string{"a:b", "ab", uuid.NewString(), strings.Repeat("a", 32)} {
		if validCustom(name, "long-enough-password") {
			t.Fatal("allowed invalid or reserved name")
		}
	}
	for _, secret := range []string{"short", strings.Repeat("a", 73), strings.Repeat(" ", 12), "line\nbreak-secret"} {
		if validCustom("sample", secret) {
			t.Fatal("allowed invalid password")
		}
	}
}

func testCustomCredentials(t *testing.T, ctx context.Context, store Store, user uuid.UUID) {
	t.Helper()
	h := Handler{Store: store}
	name := "test-" + uuid.NewString()[:16]
	const secret = `p:@" /?#%+\word`
	save := func(id uuid.UUID, username string, want int) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"username": username, "password": secret})
		req := httptest.NewRequest("PUT", "/api/v1/me/proxy/credentials", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		h.SaveCustom(rec, req.WithContext(requestcontext.WithUserID(ctx, id)))
		if rec.Code != want || strings.Contains(rec.Body.String(), "password") || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected save response status %d, want %d", rec.Code, want)
		}
	}
	save(user, name, 200)
	grant, err := store.Validate(ctx, strings.ToUpper(name), secret)
	if err != nil || !grant.Allowed || grant.UserID != user {
		t.Fatalf("custom credential rejected before IP authorization: %v", err)
	}
	if _, err := store.Validate(ctx, name, secret+"!"); err == nil {
		t.Fatal("accepted wrong secret")
	}
	other := uuid.New()
	if _, err := store.DB.Exec(ctx, "INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'test','active',true)", other, other.String()+"@example.invalid"); err != nil {
		t.Fatal(err)
	}
	defer store.DB.Exec(context.Background(), "DELETE FROM users WHERE id=$1", other)
	old, err := store.Rotate(ctx, other)
	if err != nil {
		t.Fatal(err)
	}
	save(other, strings.ToUpper(name), 409)
	var revoked bool
	if err := store.DB.QueryRow(ctx, "SELECT revoked_at IS NOT NULL FROM proxy_credentials WHERE id=$1", old.ID).Scan(&revoked); err != nil || revoked {
		t.Fatal("name conflict revoked existing credential")
	}
	if _, err := store.Rotate(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Validate(ctx, name, secret); err == nil {
		t.Fatal("custom secret remained active after rotation")
	}
}
