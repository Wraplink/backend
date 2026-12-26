package dnsregistry

import (
	"backend/internal/requestcontext"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestEdgeSelectionPostgres(t *testing.T) {
	t.Setenv("WRAPLINK_SHARED_ALLOCATIONS_ENABLED", "true")
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable migrated database")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := NewStore()
	store.Upsert("controller", "test", []string{"192.0.2.1"})
	h := NewHandler(store, "key", time.Minute, db)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now().UTC().Add(-time.Minute)
	id := uuid.New()
	ip := fmt.Sprintf("198.18.%d.%d", id[0], id[1])
	exec("INSERT INTO users(id,email,full_name,account_status) VALUES($1,$2,'test','active')", id, id.String()+"@example.invalid")
	defer db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", id)
	exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',0,'USD',1,1024)", id, id.String())
	defer db.Exec(context.Background(), "DELETE FROM plans WHERE id=$1", id)
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at) VALUES($1,$1,$1,$2,'test',0,'USD',1,1024,'active',$3,now()+interval '1 day')", id, id.String(), start)
	defer db.Exec(context.Background(), "DELETE FROM user_subscriptions WHERE id=$1", id)
	exec("INSERT INTO network_entitlements(id,user_id,subscription_id,client_ip,status,activated_at,last_activity_at) VALUES($1,$1,$1,$2,'active',$3,$3)", id, ip, start)
	agents := []string{uuid.NewString(), uuid.NewString()}
	for _, a := range agents {
		exec(`INSERT INTO network_agent_health(id,sni_capacity,diagnostics) VALUES($1,10,'{"sni_enabled":true,"gaming_dynamic_enabled":true}')`, a)
		defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", a)
	}
	var rev int64
	var original []byte
	if err := db.QueryRow(ctx, "SELECT revision,edge_settings FROM network_domain_policy_revision WHERE singleton").Scan(&rev, &original); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "UPDATE network_domain_policy_revision SET revision=revision+1,edge_settings=$1 WHERE singleton", original)
	put := func() int {
		body, _ := json.Marshal(map[string]any{"revision": rev, "settings": EdgeSettings{Enabled: true, Strategy: "session", Automatic: true, Timeout: 30, Failures: 1, Recovery: 1, Attempts: 5, Cooldown: 60, Draining: []string{agents[1]}}})
		r := httptest.NewRequest("PUT", "/", bytes.NewReader(body))
		w := httptest.NewRecorder()
		h.PutEdgeSettings(w, r.WithContext(requestcontext.WithUserID(ctx, id)))
		return w.Code
	}
	if put() != 200 || put() != 409 {
		t.Fatal("save or revision conflict")
	}
	rev++
	defer db.Exec(context.Background(), "DELETE FROM network_edge_settings_audit WHERE actor=$1", id)
	selectAgent := func(name string) string {
		body, _ := json.Marshal(map[string]any{"Entitlement": id, "Mode": "gaming", "IP": ip, "Name": name, "Revision": rev, "Candidates": agents})
		r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
		r.Header.Set("X-Network-Control-Key", "key")
		w := httptest.NewRecorder()
		NewHandler(NewStore(), "key", time.Minute, db).SelectEdge(w, r)
		var out struct{ Agent string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Agent
	}
	var wg sync.WaitGroup
	answers := make([]string, 32)
	for i := range answers {
		wg.Add(1)
		go func() { defer wg.Done(); answers[i] = selectAgent(fmt.Sprintf("test%d.invalid", i)) }()
	}
	wg.Wait()
	for _, answer := range answers {
		if answer == "" || answer != answers[0] {
			t.Fatalf("inconsistent selection %v", answers)
		}
	}
	if answers[0] != agents[0] {
		t.Fatal("draining agent selected")
	}
	exec("UPDATE network_agent_health SET status='offline' WHERE id=$1", answers[0])
	if selectAgent("drained.invalid") != "" {
		t.Fatal("drain bypass")
	}
	exec(`UPDATE network_domain_policy_revision SET edge_settings=jsonb_set(edge_settings,'{draining}','[]'),revision=revision+1 WHERE singleton`)
	rev++
	exec(`UPDATE network_domain_policy_revision SET edge_settings=edge_settings||'{"recovery":2,"attempts":1}',revision=revision+1 WHERE singleton`)
	rev++
	if selectAgent("recovering.invalid") != "" {
		t.Fatal("recovery threshold bypass")
	}
	exec("UPDATE network_agent_health SET last_seen_at=now() WHERE id=$1", agents[1])
	replacement := selectAgent("new.invalid")
	if replacement == "" || replacement == answers[0] {
		t.Fatal("failover")
	}
	exec("UPDATE network_agent_health SET status='online' WHERE id=$1", answers[0])
	if selectAgent("again.invalid") != replacement {
		t.Fatal("unexpected failback")
	}
	exec("UPDATE network_agent_health SET last_seen_at=now() WHERE id=$1", answers[0])
	exec("UPDATE network_agent_health SET status='offline' WHERE id=$1", replacement)
	exec("UPDATE network_edge_affinity SET selected_at=now()-interval '10 minutes' WHERE entitlement_id=$1", id)
	if selectAgent("limit.invalid") != "" {
		t.Fatal("replacement limit bypass")
	}
	var audit int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM network_edge_settings_audit WHERE actor=$1", id).Scan(&audit); err != nil || audit != 1 {
		t.Fatal("missing audit")
	}
	exec("UPDATE network_entitlements SET status='revoked',revoked_at=now() WHERE id=$1", id)
	if selectAgent("revoked.invalid") != "" {
		t.Fatal("revoked")
	}
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM network_edge_affinity WHERE entitlement_id=$1", id).Scan(&n); err != nil || n != 0 {
		t.Fatal("binding leaked")
	}
}
func TestEdgeInput(t *testing.T) {
	for _, body := range []string{`{}`, `{"revision":1,"settings":{"strategy":"session","timeout":301}}`, `{"revision":1,"settings":{"strategy":"other","timeout":10}}`} {
		w := httptest.NewRecorder()
		new(Handler).PutEdgeSettings(w, httptest.NewRequest("PUT", "/", bytes.NewBufferString(body)))
		if w.Code != 400 {
			t.Fatal(body)
		}
	}
	w := httptest.NewRecorder()
	new(Handler).SelectEdge(w, httptest.NewRequest("POST", "/", nil))
	if w.Code != 401 {
		t.Fatal("unprotected selection")
	}
}

func TestEdgeDatabaseUnavailable(t *testing.T) {
	db, err := pgxpool.New(t.Context(), "postgresql:///unavailable?host="+t.TempDir()+"&sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := NewHandler(NewStore(), "key", time.Minute, db)
	r := httptest.NewRequest("POST", "/", bytes.NewBufferString(`{"Name":"test.invalid","Mode":"gaming","Candidates":["a"]}`))
	r.Header.Set("X-Network-Control-Key", "key")
	w := httptest.NewRecorder()
	h.SelectEdge(w, r)
	if w.Code != 503 {
		t.Fatalf("database outage returned %d", w.Code)
	}
}
