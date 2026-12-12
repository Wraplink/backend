package dnsregistry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAdminRemoveEdgePostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := "test-remove-edge-" + time.Now().UTC().Format("150405.000000000")
	_, err = db.Exec(ctx, `INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,registered_at,last_seen_at,revision)
 VALUES($1,'test',1,0,'online',now(),now()-interval '5 minutes',nextval('network_agent_health_revision_seq'))`, id)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", id)
	h := NewHandler(NewStore(), "test", time.Minute, db)
	router := chi.NewRouter()
	router.Delete("/nodes/{type}/{id}", h.AdminRemoveNode)
	remove := func() int {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/nodes/edge/"+id, nil))
		return rec.Code
	}
	// Row lock ensures that a concurrent heartbeat wins before the deletion
	// checks last_seen_at; a refreshed node must not be removed.
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "UPDATE network_agent_health SET last_seen_at=now(),status='online' WHERE id=$1", id); err != nil {
		tx.Rollback(ctx)
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/nodes/edge/"+id, nil))
		done <- rec.Code
	}()
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := <-done; status != http.StatusConflict {
		t.Fatalf("refreshed node delete status=%d want 409", status)
	}
	var count int
	if err = db.QueryRow(ctx, "SELECT count(*) FROM network_agent_health WHERE id=$1", id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("refreshed node missing: count=%d err=%v", count, err)
	}
	if _, err = db.Exec(ctx, "UPDATE network_agent_health SET last_seen_at=now()-interval '5 minutes' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	if status := remove(); status != http.StatusNoContent {
		t.Fatalf("stale node delete status=%d want 204", status)
	}
	if status := remove(); status != http.StatusNotFound {
		t.Fatalf("missing node delete status=%d want 404", status)
	}
	// An assignment protects the inventory and health row until it is released.
	if _, err = db.Exec(ctx, `INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,registered_at,last_seen_at,revision)
 VALUES($1,'test',1,1,'online',now(),now()-interval '5 minutes',nextval('network_agent_health_revision_seq'))`, id); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(ctx, "INSERT INTO network_route_agent_ips(agent_id,public_ip,enabled,last_seen_at) VALUES($1,$2::inet,false,now())", id, "198.51.100.245")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM network_route_agent_ips WHERE agent_id=$1", id)
	_, err = db.Exec(ctx, `INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol)
 SELECT $2,id,'192.0.2.1'::inet,'tcp' FROM network_route_agent_ips WHERE agent_id=$1`, id, id+".example")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM network_route_assignments WHERE domain=$1", id+".example")
	if status := remove(); status != http.StatusConflict {
		t.Fatalf("inventory-protected node status=%d want 409", status)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM network_agent_health WHERE id=$1", id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("protected node missing: count=%d err=%v", count, err)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM network_route_agent_ips WHERE agent_id=$1", id).Scan(&count); err != nil || count != 1 {
		t.Fatalf("inventory missing: count=%d err=%v", count, err)
	}

	if _, err = db.Exec(ctx, "DELETE FROM network_route_assignments WHERE domain=$1", id+".example"); err != nil {
		t.Fatal(err)
	}
	if status := remove(); status != http.StatusNoContent {
		t.Fatalf("unassigned inventory delete status=%d want 204", status)
	}
	if err = db.QueryRow(ctx, "SELECT count(*) FROM network_route_agent_ips WHERE agent_id=$1", id).Scan(&count); err != nil || count != 0 {
		t.Fatalf("inventory remains: count=%d err=%v", count, err)
	}
	if status := remove(); status != http.StatusNotFound {
		t.Fatalf("removed node delete status=%d want 404", status)
	}

}

func TestRemovalDependenciesPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires migrated PostgreSQL")
	}
	ctx := t.Context()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id := uuid.NewString()
	user := uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO network_agent_health(id,status) VALUES($1,'offline')", id)
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", id)
	exec("INSERT INTO users(id,email,full_name) VALUES($1,$2,'test')", user, user.String()+"@example.invalid")
	defer db.Exec(context.Background(), "DELETE FROM users WHERE id=$1", user)
	exec("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',0,'USD',1,1024)", user, user.String())
	defer db.Exec(context.Background(), "DELETE FROM plans WHERE id=$1", user)
	exec("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at) VALUES($1,$1,$1,$2,'test',0,'USD',1,1024,'active',now(),now()+interval '1 day')", user, user.String())
	defer db.Exec(context.Background(), "DELETE FROM user_subscriptions WHERE id=$1", user)
	exec("INSERT INTO network_sessions(agent_id,agent_session_id,user_id,subscription_id,client_ip,mode,protocol,connected_at,last_activity_at,last_report_at) VALUES($1,'session',$2,$2,'192.0.2.1','sni','tcp',now()-interval '10 minutes',now()-interval '5 minutes',now())", id, user)
	defer db.Exec(context.Background(), "DELETE FROM network_sessions WHERE agent_id=$1", id)
	router := chi.NewRouter()
	router.Delete("/nodes/{type}/{id}", NewHandler(NewStore(), "test", time.Minute, db).AdminRemoveNode)
	check := func(kind string, status int, code string) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("DELETE", "/nodes/"+kind+"/"+id, nil))
		if rec.Code != status || !strings.Contains(rec.Body.String(), code) {
			t.Fatalf("got %d %s want %d %s", rec.Code, rec.Body.String(), status, code)
		}
	}
	check("edge", 409, "active_sessions")
	exec("UPDATE network_sessions SET last_report_at=now()-interval '5 minutes' WHERE agent_id=$1", id)
	exec("INSERT INTO network_allocations(id,domain,type,state,agent_id,revision,expires_at) VALUES(gen_random_uuid(),$1,'sni','assigned',$1,1,now()+interval '1 minute')", id)
	defer db.Exec(context.Background(), "DELETE FROM network_allocations WHERE agent_id=$1", id)
	check("edge", 409, "active_allocations")
	exec("UPDATE network_allocations SET expires_at=now()-interval '1 minute' WHERE agent_id=$1", id)
	// A dependent table unknown to the handler forces failure at the final DELETE.
	table := "removal_guard_" + strings.ReplaceAll(id, "-", "")
	exec("CREATE TABLE " + table + "(agent text REFERENCES network_agent_health(id))")
	defer db.Exec(context.Background(), "DROP TABLE "+table)
	exec("INSERT INTO "+table+" VALUES($1)", id)
	check("edge", 409, "dependent_record")
	verify := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow(ctx, "SELECT (SELECT count(*) FROM network_sessions WHERE agent_id=$1)+(SELECT count(*) FROM network_allocations WHERE agent_id=$1)", id).Scan(&n); err != nil || n != want {
			t.Fatalf("dependencies %d want %d err %v", n, want, err)
		}
	}
	verify(2)
	snapshotRevision := func() int64 {
		var rev int64
		if err := db.QueryRow(ctx, "SELECT last_value FROM network_agent_health_revision_seq").Scan(&rev); err != nil {
			t.Fatal(err)
		}
		return rev
	}
	before := snapshotRevision()
	exec("DELETE FROM " + table)
	check("edge", 204, "")
	verify(0)
	if snapshotRevision() <= before {
		t.Fatal("agent snapshot revision did not advance")
	}
	exec("INSERT INTO network_agent_health(id,proxy_capacity,last_seen_at) VALUES($1,1,now()-interval '5 minutes')", id)
	check("edge", 409, "type_changed")
	check("proxy", 204, "")
}
