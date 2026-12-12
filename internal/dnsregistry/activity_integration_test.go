package dnsregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNetworkActivityPostgres(t *testing.T) {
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
	start := time.Now().UTC().Truncate(time.Microsecond).Add(-119 * time.Minute)
	agent := uuid.NewString()
	exec("INSERT INTO network_agent_health(id) VALUES($1)", agent)
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", agent)
	defer db.Exec(context.Background(), "DELETE FROM network_sessions WHERE agent_id=$1", agent)
	for i := range 2 {
		id := uuid.New()
		ip := fmt.Sprintf("198.18.%d.%d", id[0], id[1])
		exec("INSERT INTO users(id,email,full_name) VALUES($1,$2,'test')", id, id.String()+"@example.invalid")
		defer db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", id)
		exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',0,'USD',1,1024)", id, id.String())
		defer db.Exec(context.Background(), "DELETE FROM plans WHERE id=$1", id)
		exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at) VALUES($1,$1,$1,$2,'test',0,'USD',1,1024,'active',$3,now()+interval '1 day')", id, id.String(), start)
		defer db.Exec(context.Background(), "DELETE FROM user_subscriptions WHERE id=$1", id)
		exec("INSERT INTO network_entitlements(id,user_id,subscription_id,client_ip,status,activated_at,last_activity_at) VALUES($1,$1,$1,$2,'active',$3,$3)", id, ip, start)
		check := func(expected time.Time, live bool) {
			t.Helper()
			var ok bool
			if err := db.QueryRow(ctx, "SELECT last_activity_at=$2 AND network_live(last_activity_at,$3)=$4 FROM network_entitlements WHERE id=$1", id, expected, start.Add(120*time.Minute), live).Scan(&ok); err != nil || !ok {
				t.Fatalf("expected activity %v live %t err %v", expected, live, err)
			}
		}
		if i == 0 {
			defer check(start, false)
			continue
		}
		for _, session := range []string{"busy", "idle"} {
			exec("INSERT INTO network_sessions(agent_id,agent_session_id,user_id,subscription_id,client_ip,mode,protocol,connected_at,last_activity_at,last_report_at) VALUES($1,$2,$3,$3,$4,'sni','tcp',$5,$5,now())", agent, session, id, ip, start)
		}
		exec("UPDATE network_sessions SET last_report_at=now(),upload_bytes=0 WHERE agent_id=$1", agent)
		check(start, false)
		exec("UPDATE network_sessions SET upload_bytes=1,last_activity_at=$2 WHERE agent_id=$1 AND agent_session_id='busy'", agent, start.Add(time.Hour))
		check(start.Add(time.Hour), true)
		for _, offset := range []time.Duration{118, 118, 65} {
			data, _ := json.Marshal(map[string]any{"controller": "controller", "activity": map[string]time.Time{id.String(): start.Add(offset * time.Minute)}})
			req := httptest.NewRequest("POST", "/", bytes.NewReader(data))
			req.Header.Set("X-Network-Control-Key", "key")
			w := httptest.NewRecorder()
			h.DNSActivity(w, req)
			if w.Code != 204 {
				t.Fatal(w.Code, w.Body.String())
			}
			check(start.Add(118*time.Minute), true)
		}
		// An accepted update holds the row lock as cleanup reaches the old
		// deadline. Roll back each sweep to isolate unrelated test fixtures.
		tx, err := db.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(ctx)
		if _, err = tx.Exec(ctx, "UPDATE network_entitlements SET last_activity_at=now() WHERE id=$1", id); err != nil {
			t.Fatal(err)
		}
		sweep := func(at time.Time, wantActive bool) {
			t.Helper()
			probe, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer probe.Rollback(ctx)
			if _, err = probe.Exec(ctx, "SELECT expire_idle_networks($1)", at); err != nil {
				t.Fatal(err)
			}
			var ok bool
			if err = probe.QueryRow(ctx, `SELECT (status='active')=$2 AND
 (status='active' OR disconnect_reason='IDLE_TIMEOUT') AND
 (EXISTS (SELECT FROM network_sessions WHERE subscription_id=$1 AND state='online'))=$2
 FROM network_entitlements WHERE id=$1`, id, wantActive).Scan(&ok); err != nil || !ok {
				t.Fatalf("cleanup at %s active=%t err=%v", at, wantActive, err)
			}
		}
		deadline := start.Add(238 * time.Minute)
		sweep(deadline, true)
		if err = tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		sweep(deadline, true)
		sweep(deadline.Add(2*time.Minute), false)
	}
}
