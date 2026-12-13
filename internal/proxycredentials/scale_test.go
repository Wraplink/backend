package proxycredentials

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Run only against an isolated, migrated database. Exercise 1,000 subscriptions,
// two sessions each on different agents, through the actual authenticated API.
func TestAccountingScale(t *testing.T) {
	if os.Getenv("WRAPLINK_SCALE_TEST") != "true" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cfg, err := pgxpool.ParseConfig(os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConnConfig.Database != "accounting_tests" || cfg.ConnConfig.Host != "127.0.0.1" {
		t.Fatal("requires loopback accounting_tests database")
	}
	cfg.MaxConns = 20
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	prefix := "load-" + uuid.NewString()
	token := uuid.NewString()
	var plan uuid.UUID
	if err = db.QueryRow(ctx, `INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes,unlimited_bandwidth) VALUES($1,'Scale',0,'USD',1,524288,false) RETURNING id`, prefix).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{"DELETE FROM network_agent_health WHERE id LIKE $1||'-%'", "DELETE FROM user_subscriptions WHERE plan_code=$1", "DELETE FROM users WHERE email LIKE $1||'-%'", "DELETE FROM plans WHERE code=$1"} {
			if _, err := db.Exec(context.Background(), q, prefix); err != nil {
				t.Error(err)
			}
		}
	}()
	for i := range 4 {
		node := fmt.Sprintf("%s-%d", prefix, i)
		if _, err = db.Exec(ctx, `WITH a AS (INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,last_seen_at) VALUES($1,'lab',1000,0,'online',now()) RETURNING id)
 INSERT INTO network_session_agent_credentials(agent_id,token_sha256,enabled) SELECT id,sha256($2::bytea),true FROM a`, node, []byte(token+node)); err != nil {
			t.Fatal(err)
		}
	}
	_, err = db.Exec(ctx, `WITH u AS (INSERT INTO users(email,full_name,account_status,email_verified) SELECT $1||'-'||i||'@example.invalid','Scale','active',true FROM generate_series(1,1000)i RETURNING id),
 s AS (INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at,unlimited_bandwidth)
 SELECT id,$2,$1,'Scale',0,'USD',1,524288,'active',now()-interval '1 minute',now()+interval '1 hour',false FROM u RETURNING user_id,id)
 INSERT INTO network_entitlements(user_id,subscription_id,client_ip,status,activated_at,last_activity_at)
 SELECT user_id,id,'198.18.8.0'::inet + row_number() over(),'active',now(),now() FROM s`, prefix, plan)
	if err != nil {
		t.Fatal(err)
	}
	h := EdgeAllowanceHandler{Store: Store{DB: db}}
	mux := http.NewServeMux()
	for _, action := range []string{"reserve", "activate", "settle"} {
		mux.HandleFunc("/"+action, h.Routes(action))
	}
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	client := srv.Client()
	client.Transport.(*http.Transport).MaxConnsPerHost = 64
	client.Transport.(*http.Transport).MaxIdleConnsPerHost = 64
	elapsed := make([]time.Duration, 2000)
	var wg sync.WaitGroup
	requests := make([]time.Duration, 6000)
	start := time.Now()
	for i := range elapsed {
		wg.Go(func() {
			node := fmt.Sprintf("%s-%d", prefix, i%4)
			user := i/2 + 1
			id := uuid.NewString()
			for j, step := range []struct {
				action, body string
				status       int
			}{
				{"reserve", fmt.Sprintf(`{"id":"%s","bytes":262144,"client_ip":"198.18.%d.%d"}`, id, 8+user/256, user%256), 201},
				{"activate", fmt.Sprintf(`{"id":"%s"}`, id), 204},
				{"settle", fmt.Sprintf(`{"id":"%s","upload_bytes":1024,"download_bytes":3072}`, id), 204},
			} {
				req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/"+step.action, strings.NewReader(step.body))
				req.Header.Set("Authorization", "Bearer "+token+node)
				req.Header.Set("X-Network-Agent-ID", node)
				req.Header.Set("Content-Type", "application/json")
				begin := time.Now()
				resp, err := client.Do(req)
				requests[i*3+j] = time.Since(begin)
				if err != nil {
					t.Error(err)
					return
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if resp.StatusCode != step.status {
					t.Errorf("%s returned %d", step.action, resp.StatusCode)
					return
				}
			}
			elapsed[i] = time.Since(start)
		})
	}
	wg.Wait()
	sort.Slice(elapsed, func(i, j int) bool { return elapsed[i] < elapsed[j] })
	sort.Slice(requests, func(i, j int) bool { return requests[i] < requests[j] })
	t.Logf("per request including client queue p50=%v p95=%v p99=%v max=%v", requests[2999], requests[5699], requests[5939], requests[5999])
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	var correct int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM user_subscriptions WHERE plan_id=$1 AND used_bytes=8192", plan).Scan(&correct); err != nil || correct != 1000 {
		t.Fatal("incorrect totals", correct, err)
	}
	t.Logf("1000 users, 2000 sessions, 4 agents, 6000 API requests, burst completion p50=%v p95=%v p99=%v total=%v heap=%dMiB cumulative_pool_acquire=%v", elapsed[999], elapsed[1899], elapsed[1979], time.Since(start), m.HeapAlloc>>20, db.Stat().AcquireDuration())
}
