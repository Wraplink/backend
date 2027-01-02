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

	"github.com/go-chi/chi/v5"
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
		mode, domain := "gaming", ""
		probe := name == "maintenance.invalid"
		if probe {
			mode, domain = "developer", name
		}
		body, _ := json.Marshal(map[string]any{"Entitlement": id, "Mode": mode, "Domain": domain, "IP": ip, "Name": name, "Probe": probe, "Revision": rev, "Candidates": agents})
		r := httptest.NewRequest("POST", "/", bytes.NewReader(body))
		r.Header.Set("X-Network-Control-Key", "key")
		w := httptest.NewRecorder()
		NewHandler(NewStore(), "key", time.Minute, db).SelectEdge(w, r)
		if w.Code != 200 && probe {
			t.Fatalf("first selection after allocation maintenance: HTTP %d", w.Code)
		}
		var out struct{ Agent string }
		json.Unmarshal(w.Body.Bytes(), &out)
		return out.Agent
	}
	// Expiry passes synchronize routes even on an SNI-only deployment.
	exec("INSERT INTO user_connection_modes(user_id,mode) VALUES($1,'developer') ON CONFLICT(user_id) DO UPDATE SET mode='developer'", id)
	exec(`INSERT INTO network_allocations(id,domain,type,state,agent_id,address,address_ipv6,revision,expires_at)
    VALUES ($1,'maintenance.invalid','sni','active',$2,'192.0.2.212','2001:db8::212',1,now()+interval '1 minute')`, id, agents[0])
	defer db.Exec(context.Background(), "DELETE FROM network_allocations WHERE id=$1", id)
	if err := ExpireAllocations(ctx, db); err != nil {
		t.Fatal(err)
	}
	if selectAgent("maintenance.invalid") != agents[0] {
		t.Fatal("no eligible edge after maintenance")
	}
	exec("UPDATE user_connection_modes SET mode='gaming' WHERE user_id=$1", id)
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
	exec("UPDATE network_domain_policy_revision SET revision=revision+1 WHERE singleton")
	if selectAgent("stale.invalid") != "" {
		t.Fatal("accepted stale policy")
	}
	rev++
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
	// Administrative revocation supersedes a switch limit and removes the old binding.
	router := chi.NewRouter()
	router.Put("/{type}/{id}", h.NodeStatus)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest("PUT", "/edge/"+replacement, bytes.NewBufferString(`{"enabled":false}`)).WithContext(requestcontext.WithUserID(ctx, id)))
	defer db.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", replacement)
	if rec.Code != 202 {
		t.Fatal(rec.Code, rec.Body)
	}
	if got := selectAgent("after-disable.invalid"); got != answers[0] {
		t.Fatalf("disabled affinity retained: %q", got)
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

func TestEdgeSettingsSaveDuringPolicyChurnPostgres(t *testing.T) {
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
	var original []byte
	if err := db.QueryRow(ctx, "SELECT edge_settings FROM network_domain_policy_revision WHERE singleton").Scan(&original); err != nil {
		t.Fatal(err)
	}
	actor := uuid.New()
	defer db.Exec(context.Background(), "DELETE FROM network_edge_settings_audit WHERE actor=$1", actor)
	defer db.Exec(context.Background(), "UPDATE network_domain_policy_revision SET revision=revision+1,edge_settings=$1 WHERE singleton", original)
	h := NewHandler(NewStore(), "key", time.Minute, db)
	type snapshot struct {
		Revision int64        `json:"revision"`
		Version  string       `json:"edge_settings_version"`
		Settings EdgeSettings `json:"edge_settings"`
	}
	get := func() snapshot {
		t.Helper()
		w := httptest.NewRecorder()
		h.AdminPolicies(w, httptest.NewRequest("GET", "/?page=1&pageSize=1", nil).WithContext(ctx))
		var out snapshot
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Version) != 64 {
			t.Fatalf("invalid settings snapshot: %d %s", w.Code, w.Body.String())
		}
		return out
	}
	put := func(before snapshot, settings EdgeSettings) *httptest.ResponseRecorder {
		body, err := json.Marshal(map[string]any{"revision": before.Revision, "edge_settings_version": before.Version, "settings": settings})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.PutEdgeSettings(w, httptest.NewRequest("PUT", "/", bytes.NewReader(body)).WithContext(requestcontext.WithUserID(ctx, actor)))
		return w
	}
	for _, strategy := range []string{"session", "domain", "client", "round_robin"} {
		before := get()
		// Simulate an unrelated policy publish without editing edge settings.
		if _, err := db.Exec(ctx, "UPDATE network_domain_policy_revision SET revision=revision+1 WHERE singleton"); err != nil {
			t.Fatal(err)
		}
		afterChurn := get()
		if afterChurn.Revision <= before.Revision || afterChurn.Version != before.Version {
			t.Fatalf("unrelated revision changed the settings token: %+v -> %+v", before, afterChurn)
		}
		wanted := before.Settings
		wanted.Strategy = strategy
		wanted.CNAME = strategy == "session"
		wanted.Depth, wanted.Lifetime = 8, 30
		wanted.Diagnostics = true
		wanted.Enabled = true
		wanted.Automatic = !wanted.Automatic
		w := put(before, wanted)
		if w.Code != 200 {
			t.Fatalf("save after policy churn: %d %s", w.Code, w.Body.String())
		}
		var saved snapshot
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		loaded := get()
		if loaded.Settings.CNAME != wanted.CNAME || loaded.Settings.Depth != 8 || loaded.Settings.Lifetime != 30 || !loaded.Settings.Diagnostics || loaded.Version != saved.Version || loaded.Version == before.Version || loaded.Settings.Strategy != strategy || !loaded.Settings.Enabled || loaded.Settings.Automatic != wanted.Automatic {
			t.Fatalf("settings not persisted: %+v", loaded)
		}
		wanted.Enabled = false
		wanted.CNAME = false
		if stale := put(before, wanted); stale.Code != 409 {
			t.Fatalf("stale settings token accepted: %d %s", stale.Code, stale.Body.String())
		}
		if disabled := put(loaded, wanted); disabled.Code != 200 {
			t.Fatalf("disable failed: %d %s", disabled.Code, disabled.Body.String())
		}
		if get().Settings.Enabled {
			t.Fatal("false value not persisted")
		}
	}
	var audits int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM network_edge_settings_audit WHERE actor=$1", actor).Scan(&audits); err != nil || audits != 8 {
		t.Fatalf("expected eight successful audited saves: %d, %v", audits, err)
	}
}

func TestEffectiveRouteRevisionPostgres(t *testing.T) {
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
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	read := func() int64 {
		t.Helper()
		var v int64
		if err := tx.QueryRow(ctx, "SELECT revision FROM network_domain_policy_revision WHERE singleton FOR UPDATE").Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	expected := read()
	check := func(delta int64, query string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
		expected += delta
		if got := read(); got != expected {
			t.Fatalf("revision %d, want %d after %s", got, expected, query)
		}
	}
	check(0, "UPDATE network_route_assignments SET state='pending' WHERE false")
	check(0, "DELETE FROM network_route_assignments WHERE false")
	check(0, "INSERT INTO network_route_assignments SELECT * FROM network_route_assignments WHERE false")
	agent := uuid.NewString()
	check(0, `INSERT INTO network_route_agent_ips(agent_id,public_ip)
 VALUES ($1,'192.0.2.231'),($1,'192.0.2.232')`, agent)
	check(1, `INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol)
 SELECT id::text||'.invalid',id,'192.0.2.233','tcp' FROM network_route_agent_ips WHERE agent_id=$1`, agent)
	const filter = " WHERE agent_ip_id IN (SELECT id FROM network_route_agent_ips WHERE agent_id=$1)"
	check(0, "UPDATE network_route_assignments SET updated_at=clock_timestamp(),state=state"+filter, agent)
	check(1, "UPDATE network_route_assignments SET state='active'"+filter, agent)
	check(1, "UPDATE network_route_assignments SET generation=generation+1"+filter, agent)
	check(1, "UPDATE network_route_assignments SET destination_port_start=443,destination_port_end=443"+filter, agent)
	check(1, "DELETE FROM network_route_assignments"+filter, agent)
}

func TestCNAMEValidation(t *testing.T) {
	s := EdgeSettings{Strategy: "session", Timeout: 30, Failures: 1, Recovery: 1, Attempts: 1}
	if !s.valid() {
		t.Fatal("legacy settings")
	}
	s.CNAME = true
	s.Depth = 8
	s.Lifetime = 30
	if s.valid() {
		t.Fatal("no selector")
	}
	s.Enabled = true
	if !s.valid() {
		t.Fatal("session")
	}
	for _, edit := range []func(*EdgeSettings){
		func(v *EdgeSettings) { v.Strategy = "domain" }, func(v *EdgeSettings) { v.Depth = 17 }, func(v *EdgeSettings) { v.Lifetime = 301 }, func(v *EdgeSettings) { v.Depth = 0 }, func(v *EdgeSettings) { v.Lifetime = -1 },
	} {
		v := s
		edit(&v)
		if v.valid() {
			t.Fatal(v)
		}
	}
}
