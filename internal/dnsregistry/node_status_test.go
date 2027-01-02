package dnsregistry

import (
	"backend/internal/requestcontext"
	"backend/internal/routeinventory"
	"context"
	"encoding/json"
	"fmt"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestNodeLifecyclePostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("needs PostgreSQL")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	_, err = db.Exec(ctx, "INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,registered_at,last_seen_at,revision) VALUES($1,'test',1,1,'online',now(),now(),1)", id)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, "DELETE FROM network_agent_health WHERE id=$1", id)
	defer db.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", id)
	h := NewHandler(NewStore(), "test", time.Minute, db)
	router := chi.NewRouter()
	router.Put("/{type}/{id}", h.NodeStatus)
	actor := requestcontext.WithUserID(ctx, uuid.New())
	change := func(c context.Context, body string, want int) {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("PUT", "/edge/"+id, strings.NewReader(body)).WithContext(c))
		if rec.Code != want {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
	}
	change(ctx, `{"enabled":false}`, 403)
	change(actor, `{}`, 400)
	for range 2 {
		change(actor, `{"enabled":false,"reason":"maintenance"}`, 202)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_id":"`+id+`"}`))
	req.Header.Set("X-Network-Control-Key", "test")
	h.HeartbeatAgent(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Code)
	}
	leases, err := PollAllocations(ctx, db, id, 1, 1, time.Minute)
	if err != nil || len(leases) != 0 {
		t.Fatal(err, leases)
	}
	var disabled bool
	var count int
	if err := db.QueryRow(ctx, "SELECT proxy_disabled,(SELECT count(*) FROM network_node_events WHERE node_id=$1) FROM network_agent_health WHERE id=$1", id).Scan(&disabled, &count); err != nil || !disabled || count != 1 {
		t.Fatal(err, disabled, count)
	}
	change(actor, `{"enabled":true}`, 202)
	// A delayed acknowledgement from the disabled incarnation cannot re-admit the edge.
	var latest int64
	if err := db.QueryRow(ctx, "SELECT max(seq) FROM network_node_events WHERE node_id=$1", id).Scan(&latest); err != nil {
		t.Fatal(err)
	}
	for _, rev := range []int64{latest - 1, latest} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_id":"`+id+`","capacity":{"sni":1,"route":1}}`))
		req.Header.Set("X-Network-Control-Key", "test")
		req.Header.Set("X-Node-Applied", strconv.FormatInt(rev, 10))
		h.RegisterAgent(rec, req)
		var ready bool
		if rec.Code != 200 || db.QueryRow(ctx, "SELECT network_node_synced('edge',$1)", id).Scan(&ready) != nil || ready != (rev == latest) {
			t.Fatal(rec.Code, ready)
		}
	}
	domain := id + ".example"
	if _, err = db.Exec(ctx, "INSERT INTO network_domain_policies(domain,mode) VALUES($1,'hijack')", domain); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(ctx, "DELETE FROM network_domain_policies WHERE domain=$1", domain)
	defer db.Exec(ctx, "DELETE FROM network_allocations WHERE domain=$1", domain)
	if err = ReconcileAllocations(ctx, db); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, e := PollAllocations(ctx, db, id, 1, 1, time.Minute); e != nil {
				t.Error(e)
			}
		})
	}
	change(actor, `{"enabled":false}`, 202)
	wg.Wait()
	if err = db.QueryRow(ctx, "SELECT count(*) FROM network_allocations WHERE agent_id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	if leases, err := PollAllocations(ctx, db, id, 1, 1, time.Minute); err != nil || len(leases) != 0 {
		t.Fatal("new lease after disable", err)
	}
}

func TestDNSLifecyclePostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("needs PostgreSQL")
	}
	ctx := requestcontext.WithUserID(context.Background(), uuid.New())
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	defer db.Exec(ctx, "DELETE FROM network_dns_admin WHERE id=$1", id)
	defer db.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", id)
	h := NewHandler(NewStore(), "test", time.Minute, db)
	register := func(applied int64) (bool, int64) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{"id":"`+id+`","addresses":["192.0.2.88","2001:db8::88"]}`))
		req.Header.Set("X-Network-Control-Key", "test")
		req.Header.Set("X-Node-Applied", strconv.FormatInt(applied, 10))
		h.Register(rec, req)
		var state struct {
			Disabled bool
			Version  int64
		}
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &state) != nil {
			t.Fatal(rec.Code, rec.Body)
		}
		return state.Disabled, state.Version
	}
	change := func(enabled bool) {
		router := chi.NewRouter()
		router.Put("/{type}/{id}", h.NodeStatus)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("PUT", "/dns/"+id, strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, enabled))).WithContext(ctx))
		if rec.Code != 202 {
			t.Fatal(rec.Code, rec.Body)
		}
	}
	check := func(want bool) {
		got := slices.Contains(h.store.SelectAddresses(100, time.Minute), "192.0.2.88")
		if got != want {
			t.Fatalf("expected allocation eligibility %v, got %v", want, got)
		}
	}
	// Simulate a DNS identity captured by the schema-152 Backend before cutover.
	if _, err := db.Exec(ctx, "INSERT INTO network_dns_admin(id,addresses) VALUES($1,ARRAY['192.0.2.88'])", id); err != nil {
		t.Fatal(err)
	}
	register(0)
	check(true)
	change(false)
	h = NewHandler(NewStore(), "test", time.Minute, db)
	check(false)
	disabled, old := register(0)
	if !disabled || old == 0 {
		t.Fatal("restart lost restriction")
	}
	register(old)
	check(false)
	change(true)
	check(false)
	disabled, current := register(old)
	if disabled || current <= old {
		t.Fatal("stale registration overwrote change")
	}
	check(false)
	register(current)
	check(true)
}

func TestAdministrativeRouteFailoverPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("needs PostgreSQL")
	}
	ctx := requestcontext.WithUserID(t.Context(), uuid.New())
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, protocol := range []string{"tcp", "udp", "tcp_udp"} {
		t.Run(protocol, func(t *testing.T) {
			old, spare := uuid.NewString(), uuid.NewString()
			domain := old + ".example"
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			for i, id := range []string{old, spare} {
				exec("INSERT INTO network_agent_health(id,route_capacity,status) VALUES($1,1,'online')", id)
				defer db.Exec(ctx, "DELETE FROM network_agent_health WHERE id=$1", id)
				defer db.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", id)
				exec("INSERT INTO network_route_agent_ips(agent_id,public_ip,last_seen_at) VALUES($1,$2::inet,now())", id, fmt.Sprintf("198.51.100.%d", 220+i))
				defer db.Exec(ctx, "DELETE FROM network_route_agent_ips WHERE agent_id=$1", id)
			}
			exec(`INSERT INTO network_domain_policies(domain,mode,route) VALUES($1,'route',jsonb_build_object('protocol',$2::text,'destination_ip','192.0.2.2'))`, domain, protocol)
			defer db.Exec(ctx, "DELETE FROM network_domain_policies WHERE domain=$1", domain)
			exec(`INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol,state) SELECT $1,id,'192.0.2.2',$3,'active' FROM network_route_agent_ips WHERE agent_id=$2`, domain, old, protocol)
			defer db.Exec(ctx, "DELETE FROM network_route_assignments WHERE domain=$1", domain)
			defer db.Exec(ctx, "DELETE FROM network_allocations WHERE domain=$1", domain)
			lease := uuid.NewString()
			exec(`INSERT INTO network_allocations(id,domain,type,state,agent_id,address,generation,destination_ip,protocol,revision,expires_at) VALUES ($1,$2,'route','active',$3,'198.51.100.220',1,'192.0.2.2',$4,0,now()+interval '1 minute')`, lease, domain, old, protocol)
			h := NewHandler(NewStore(), "test", time.Minute, db)
			router := chi.NewRouter()
			router.Put("/{type}/{id}", h.NodeStatus)
			change := func(id string, enabled bool) {
				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, httptest.NewRequest("PUT", "/edge/"+id, strings.NewReader(fmt.Sprintf(`{"enabled":%t}`, enabled))).WithContext(ctx))
				if rec.Code != 202 {
					t.Fatal(rec.Code, rec.Body)
				}
			}
			check := func(want string) {
				if err := routeinventory.Reconcile(ctx, db, time.Minute, "", ""); err != nil {
					t.Fatal(err)
				}
				if err := ReconcileAllocations(ctx, db); err != nil {
					t.Fatal(err)
				}
				var got string
				if err := db.QueryRow(ctx, `SELECT coalesce((SELECT agent_id FROM network_allocations WHERE domain=$1 AND protocol=$2),'')`, domain, protocol).Scan(&got); err != nil || got != want {
					t.Fatalf("route %s owner %s want %s: %v", protocol, got, want, err)
				}
			}
			change(old, false)
			releases, err := RenewAllocations(ctx, db, old, []string{lease}, time.Minute)
			if err != nil || len(releases) != 1 {
				t.Fatal(releases, err)
			}
			check(spare)
			change(spare, false)
			check("")
			change(old, true)
			check("")
			var version int64
			if err := db.QueryRow(ctx, "SELECT max(seq) FROM network_node_events WHERE node_id=$1", old).Scan(&version); err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/", strings.NewReader(`{"agent_id":"`+old+`"}`))
			req.Header.Set("X-Network-Control-Key", "test")
			req.Header.Set("X-Node-Applied", strconv.FormatInt(version, 10))
			h.HeartbeatAgent(httptest.NewRecorder(), req)
			check(old)
		})
	}
}
