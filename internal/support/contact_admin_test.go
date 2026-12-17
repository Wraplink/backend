package support_test

import (
	"backend/internal/payments"
	"backend/internal/requestcontext"
	"backend/internal/support"
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestContactLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated PostgreSQL")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, e := db.Exec(ctx, sql, args...); e != nil {
			t.Fatal(e)
		}
	}
	admin, id := uuid.New(), uuid.New()
	exec("INSERT INTO users(id,email,full_name) VALUES($1,$2,'Reviewer')", admin, admin.String()+"@example.test")
	defer exec("DELETE FROM users WHERE id=$1", admin)
	h := support.NewHandler(db)
	p := payments.NewHandler(payments.NewService(payments.NewRepository(db)))
	router := chi.NewRouter()
	contacts := router.With(p.SectionMiddleware(payments.PermissionContactMessages))
	contacts.Get("/contacts", h.AdminContactMessages)
	contacts.Patch("/contacts/{id}/status", h.ContactStatus)
	router.Get("/operations", p.Operations(func() time.Duration { return time.Minute }))
	call := func(path, body string, code int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "PATCH"
		}
		r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(requestcontext.WithUserID(ctx, admin))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	patch := "/contacts/" + id.String() + "/status"
	call("/contacts", "", 403)
	call(patch, `{"status":"closed","version":0}`, 403)
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'contact_messages')", admin)
	count := func() int {
		var res struct{ Contacts *struct{ Count int } }
		if json.Unmarshal([]byte(call("/operations", "", 200)), &res) != nil || res.Contacts == nil {
			t.Fatal("missing queue")
		}
		return res.Contacts.Count
	}
	base := count()
	exec("INSERT INTO contact_messages(id,name,email,subject,message,created_at) VALUES($1,'Sender','sender@example.test',$2,'test body',now()-interval '60 days')", id, id.String())
	defer exec("DELETE FROM contact_messages WHERE id=$1", id)
	defer exec("DELETE FROM contact_status_events WHERE message_id=$1", id)
	list := "/contacts?search=" + id.String() + "&status="
	if count() != base+1 || !strings.Contains(call(list+"actionable", "", 200), `"status":"new"`) {
		t.Fatal("historical new contact not actionable")
	}
	call(list+"bogus", "", 400)
	call(patch, `{"status":"bogus","version":0}`, 400)
	call(patch, `{"status":"closed","version":0,"actor":"other"}`, 400)
	call(patch, `{"status":"new","version":0}`, 204)
	for i, status := range []string{"in_progress", "answered", "closed", "new"} {
		body := fmt.Sprintf(`{"status":%q,"version":%d}`, status, i)
		call(patch, body, 200)
		call(patch, body, 409)
		expected := base
		if i == 0 || i == 3 {
			expected++
		}
		if count() != expected {
			t.Fatal("wrong actionable count", status)
		}
		data := call(list+status, "", 200)
		if !strings.Contains(data, admin.String()) || !strings.Contains(data, "Reviewer") || !strings.Contains(data, `"changedAt":"`) {
			t.Fatal(data)
		}
		if strings.Contains(call(list+"actionable", "", 200), id.String()) != (expected > base) {
			t.Fatal("wrong action filter")
		}
	}
	var events int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM contact_status_events WHERE actor_id=$1 AND message_id=$2 AND changed_at IS NOT NULL", admin, id).Scan(&events); err != nil || events != 4 {
		t.Fatal(events, err)
	}
}
