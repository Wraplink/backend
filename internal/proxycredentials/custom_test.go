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
	// Exercise the same node request used by HTTPS CONNECT, before any IP grant.
	const node = "custom-test"
	token := uuid.NewString()
	h.NodeTokens = map[string]string{node: token}
	authenticate := func(password string, want int) Grant {
		t.Helper()
		body, _ := json.Marshal(map[string]string{
			"node_id": node, "username": strings.ToUpper(name), "password": password,
		})
		req := httptest.NewRequest("POST", "/api/v1/internal/network/proxy/authenticate", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.Authenticate(rec, req.WithContext(ctx))
		var grant Grant
		if rec.Code != want || json.Unmarshal(rec.Body.Bytes(), &grant) != nil {
			t.Fatalf("node authentication returned %d, want %d", rec.Code, want)
		}
		return grant
	}
	grant := authenticate(secret, 200)
	if !grant.Allowed || grant.UserID != user || grant.Ticket == "" || grant.TunnelID == uuid.Nil {
		t.Fatal("missing custom password tunnel grant")
	}
	authenticate(secret+"!", 401)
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
	authenticate(secret, 401)
	if _, err := store.ValidateTicket(ctx, grant.CredentialID); err == nil {
		t.Fatal("rotated custom credential still authorized renewal")
	}
}
