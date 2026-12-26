package dnsregistry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run only on a fresh isolated database without other policy writers.
func TestEdgeLoadPostgres(t *testing.T) {
	if os.Getenv("EDGE_LOAD_TEST") != "1" || os.Getenv("TEST_DATABASE_URL") == "" {
		t.Skip("opt-in disposable database test")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, os.Getenv("TEST_DATABASE_URL"))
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
	// Exercise the planner with pre-burst statistics. The previous join
	// could rescan the entitlement for every newly inserted subscription.
	exec("ANALYZE user_subscriptions")
	const n = 1000
	ids := make([]string, n)
	ips := make([]string, n)
	for i := range ids {
		ids[i] = uuid.NewString()
		ips[i] = fmt.Sprintf("198.19.%d.%d", i/250, i%250+1)
	}
	agents := []string{uuid.NewString(), uuid.NewString()}
	plan := uuid.NewString()
	exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',0,'USD',1,1024)", plan, plan)
	defer db.Exec(context.Background(), "DELETE FROM plans WHERE id=$1", plan)
	exec(`INSERT INTO users(id,email,full_name,account_status) SELECT id,id||'@example.invalid','fixture','active' FROM unnest($1::uuid[]) id`, ids)
	defer db.Exec(context.Background(), "DELETE FROM users WHERE id=ANY($1::uuid[])", ids)
	exec(`INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at)
 SELECT id,id,$2::uuid,$3,'test',0,'USD',1,1024,'active',now()-interval '1 minute',now()+interval '1 day' FROM unnest($1::uuid[]) id`, ids, plan, plan)
	defer db.Exec(context.Background(), "DELETE FROM user_subscriptions WHERE plan_id=$1", plan)
	exec(`INSERT INTO network_entitlements(id,user_id,subscription_id,client_ip,status,last_activity_at)
 SELECT id,id,id,ip::inet,'active',now() FROM unnest($1::uuid[],$2::text[]) f(id,ip)`, ids, ips)
	exec(`INSERT INTO network_agent_health(id,sni_capacity,diagnostics) SELECT id,1000,'{"sni_enabled":true,"gaming_dynamic_enabled":true}' FROM unnest($1::text[]) id`, agents)
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=ANY($1::text[])", agents)
	var rev int64
	var original []byte
	if err := db.QueryRow(ctx, "SELECT revision,edge_settings FROM network_domain_policy_revision WHERE singleton").Scan(&rev, &original); err != nil {
		t.Fatal(err)
	}
	exec(`UPDATE network_domain_policy_revision SET revision=revision+1,edge_settings=jsonb_set(edge_settings,'{enabled}','true') WHERE singleton`)
	defer db.Exec(context.Background(), "UPDATE network_domain_policy_revision SET revision=revision+1,edge_settings=$1 WHERE singleton", original)
	h := NewHandler(NewStore(), "test", time.Minute, db)
	durations := make([]time.Duration, n)
	answers := make([]string, n)
	var wg sync.WaitGroup
	beforePool := db.Stat()
	var deadlocks int64
	if err := db.QueryRow(ctx, "SELECT deadlocks FROM pg_stat_database WHERE datname=current_database()").Scan(&deadlocks); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(map[string]any{"Entitlement": ids[i], "Mode": "gaming", "IP": ips[i], "Name": "load.invalid", "Revision": rev + 1, "Candidates": agents})
			req := httptest.NewRequest("POST", "/", bytes.NewReader(body))
			req.Header.Set("X-Network-Control-Key", "test")
			w := httptest.NewRecorder()
			before := time.Now()
			h.SelectEdge(w, req)
			durations[i] = time.Since(before)
			var result struct{ Agent string }
			json.Unmarshal(w.Body.Bytes(), &result)
			answers[i] = result.Agent
		}()
	}
	wg.Wait()
	elapsed := time.Since(start)
	afterPool := db.Stat()
	var newDeadlocks int64
	if err := db.QueryRow(ctx, "SELECT deadlocks FROM pg_stat_database WHERE datname=current_database()").Scan(&newDeadlocks); err != nil {
		t.Fatal(err)
	}
	t.Logf("throughput=%.1f/s queued_acquires=%d cumulative_pool_wait=%s deadlock_delta=%d", n/elapsed.Seconds(), afterPool.EmptyAcquireCount()-beforePool.EmptyAcquireCount(), afterPool.EmptyAcquireWaitTime()-beforePool.EmptyAcquireWaitTime(), newDeadlocks-deadlocks)
	slices.Sort(durations)
	counts := map[string]int{}
	for _, a := range answers {
		counts[a]++
	}
	t.Logf("elapsed=%v p50=%v p95=%v p99=%v pool=%d distribution=%d/%d errors=%d", elapsed, durations[500], durations[950], durations[990], db.Stat().TotalConns(), counts[agents[0]], counts[agents[1]], counts[""])
	if counts[""] != 0 || counts[agents[0]] == 0 || counts[agents[1]] == 0 {
		t.Fatal("failed selection or imbalance")
	}
}
