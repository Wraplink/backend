package payments

import (
	"backend/internal/requestcontext"
	"context"
	"encoding/json"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestReportingPeriod(t *testing.T) {
	for _, bad := range [][2]string{{"2025-01-01", ""}, {"2025-03-01", "2025-02-01"}, {"2024-01-01", "2025-01-01"}} {
		if _, ok := reportDates(bad[0], bad[1]); ok {
			t.Fatal(bad)
		}
	}
	a, ok := reportDates("2026-01-01", "2026-01-01")
	if !ok || a[0].(time.Time).UTC().Format(time.RFC3339) != "2025-12-31T20:30:00Z" {
		t.Fatal(a)
	}
}
func TestOperationsDatabase(t *testing.T) {
	url := os.Getenv("OPERATIONS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires isolated migrated PostgreSQL")
	}
	ctx := context.Background()
	db, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	id := uuid.New()
	plan := uuid.New()
	sub := uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO users(id,email,full_name) VALUES($1,$2,'Admin')", id, id.String()+"@example.test")
	defer exec("DELETE FROM plans WHERE id=$1", plan)
	defer exec("DELETE FROM users WHERE id=$1", id)
	h := NewHandler(NewService(NewRepository(db)))
	call := func(body string, code int) string {
		r := httptest.NewRequest("GET", "/?from=2026-01-01&to=2026-01-01", strings.NewReader(body))
		r = r.WithContext(requestcontext.WithUserID(ctx, id))
		w := httptest.NewRecorder()
		if body == "" {
			h.Operations(func() time.Duration { return time.Minute })(w, r)
		} else {
			h.ReadOperations(w, r)
		}
		if w.Code != code {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	call("", 403)
	exec("INSERT INTO admin_section_permissions(user_id,permission) VALUES($1,'support')", id)
	if strings.Contains(call("", 200), "revenue") {
		t.Fatal("financial data leaked")
	}
	call(`{"agents":"a"}`, 403)
	defer exec("DELETE FROM support_tickets WHERE user_id=$1", id)
	exec("INSERT INTO support_tickets(user_id,subject,category) VALUES($1,'testing','other')", id)
	var before, after map[string]json.RawMessage
	if json.Unmarshal([]byte(call("", 200)), &before) != nil {
		t.Fatal("invalid response")
	}
	var ticket struct {
		Count      int
		FirstReply int
		Version    string
	}
	if json.Unmarshal(before["tickets"], &ticket) != nil || ticket.Count < 1 || ticket.FirstReply < 1 || ticket.Version == "" {
		t.Fatal("missing open ticket")
	}
	call(`{"tickets":"`+ticket.Version+`"}`, 200)
	if json.Unmarshal([]byte(call("", 200)), &after) != nil || string(before["tickets"]) != string(after["tickets"]) || !strings.Contains(string(after["reads"]), ticket.Version) {
		t.Fatal("acknowledgment changed task state")
	}
	exec("UPDATE support_tickets SET updated_at=updated_at+interval '1 minute' WHERE user_id=$1", id)
	if strings.Contains(call("", 200), `"version":"`+ticket.Version+`"`) {
		t.Fatal("new activity was suppressed")
	}
	call(`{"tickets":"v1"}`, 200)
	exec("INSERT INTO access_admins(user_id) VALUES($1)", id)
	exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',10,'IRR',30,100)", plan, plan.String())
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,'test','test',10,'IRR',30,100)", sub, id, plan)
	exec(`INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at) VALUES
 ($1,$2,'wallet',10,'IRR','succeeded','a','2025-12-31 20:31Z'),($1,null,'gateway',10,'IRR','succeeded','b','2026-01-01 00:00Z'),($1,$2,'gateway',99,'IRR','failed','c','2026-01-01 00:00Z')`, id, sub)
	body := call("", 200)
	var data map[string]any
	if json.Unmarshal([]byte(body), &data) != nil || !strings.Contains(body, `"total":"10"`) || !strings.Contains(body, `"tickets":"v1"`) {
		t.Fatal(body)
	}
	for _, k := range []string{"activity", "orders", "users", "network", "agents", "delivery", "tickets", "contacts", "failed"} {
		if data[k] == nil {
			t.Error(k, body)
		}
	}
}
