package proxycredentials

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/internal/networksessions"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProxyAccountingAndTargetedDisconnectPostgres(t *testing.T) {
	for _, transport := range []struct{ name, wire string }{{"tcp-legacy", ""}, {"udp", "udp"}} {
		t.Run(transport.name, func(t *testing.T) { testProxyAccountingAndTargetedDisconnect(t, transport.wire) })
	}
}

func testProxyAccountingAndTargetedDisconnect(t *testing.T, wireProtocol string) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := Store{DB: db}
	code := "proxy-test-" + uuid.NewString()
	node := "proxy-" + uuid.NewString()
	var user, plan, subscription uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO users(email,full_name,account_status,email_verified) VALUES($1,'Proxy integration','active',true) RETURNING id`, code+"@example.invalid").Scan(&user); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, cleanup := range []struct {
			sql string
			arg any
		}{
			{"DELETE FROM network_disconnect_commands WHERE agent_id=$1", node},
			{"DELETE FROM network_sessions WHERE agent_id=$1", node},
			{"DELETE FROM network_agent_health WHERE id=$1", node},
			{"DELETE FROM user_subscriptions WHERE user_id=$1", user},
			{"DELETE FROM users WHERE id=$1", user},
			{"DELETE FROM plans WHERE id=$1", plan},
		} {
			if _, err := db.Exec(ctx, cleanup.sql, cleanup.arg); err != nil {
				t.Errorf("fixture cleanup: %v", err)
			}
		}
	}()
	if err := db.QueryRow(ctx, `INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes)
		VALUES($1,'Proxy integration',0,'USD',1,1024) RETURNING id`, code).Scan(&plan); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,
		duration_days,data_limit_bytes,status,starts_at,expires_at)
		VALUES($1,$2,$3,'Proxy integration',0,'USD',1,1024,'active',now()-interval '1 minute',now()+interval '1 day')
		RETURNING id`, user, plan, code).Scan(&subscription); err != nil {
		t.Fatal(err)
	}
	testCustomCredentials(t, ctx, store, user)
	credential, err := store.Rotate(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	// A password grant must work before any IP entitlement exists.
	verifiedGrant, err := store.Validate(ctx, credential.ID.String(), credential.Password)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterNode(ctx, node, "test", 32); err != nil {
		t.Fatal(err)
	}
	verifyTunnelTickets(t, store, node, verifiedGrant)
	ip := fmt.Sprintf("2001:db8:%x:%x:%x:%x:%x:%x", user[0:2], user[2:4], user[4:6], user[6:8], user[8:10], user[10:12])
	if _, err := db.Exec(ctx, `INSERT INTO network_entitlements(user_id,subscription_id,client_ip,status,activated_at,last_activity_at)
		VALUES($1,$2,$3,'active',now(),now())`, user, subscription, ip); err != nil {
		t.Fatal(err)
	}
	// An active IP entitlement must never rescue a wrong password.
	if grant, err := store.Validate(ctx, credential.ID.String(), "!"+credential.Password[1:]); err == nil || grant.Allowed {
		t.Fatal("invalid credentials accepted with active IP entitlement")
	}
	routeAgent := "route-" + uuid.NewString()
	allocation := uuid.New()
	if _, err := db.Exec(ctx, `INSERT INTO network_agent_health(id,route_capacity,status,last_seen_at) VALUES($1,1,'online',now())`, routeAgent); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", routeAgent)
	routeDomain := routeAgent + ".example"
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO network_domain_policies(domain,mode,route) VALUES($1,'route','{"protocol":"tcp_udp"}')`, routeDomain); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO network_route_agent_ips(agent_id,public_ip,last_seen_at) VALUES($1,'2001:db8:125::245',now())`, routeAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO network_route_assignments(domain,agent_ip_id,destination_ip,protocol,state,generation)
		SELECT $1,id,'192.0.2.2','tcp_udp','active',1 FROM network_route_agent_ips WHERE agent_id=$2`, routeDomain, routeAgent); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO network_allocations(id,domain,type,state,agent_id,address,generation,destination_ip,protocol,revision,expires_at)
		VALUES($1,$2,'route','active',$3,'2001:db8:125::245',1,'192.0.2.2','tcp_udp',0,now()+interval '10 minutes')`, allocation, routeDomain, routeAgent); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	defer db.Exec(context.Background(), "DELETE FROM network_route_agent_ips WHERE agent_id=$1", routeAgent)
	defer db.Exec(context.Background(), "DELETE FROM network_domain_policies WHERE domain=$1", routeDomain)
	defer db.Exec(context.Background(), "DELETE FROM network_route_assignments WHERE domain=$1", routeDomain)
	defer db.Exec(context.Background(), "DELETE FROM network_allocations WHERE id=$1", allocation)
	verifySharedRouteBudget(t, store, credential.ID, subscription, node, routeAgent, allocation, ip)
	// Distinct requests on distinct nodes compete for one subscription row.
	allowances := make(chan Reservation, 16)
	var contenders sync.WaitGroup
	for i := range 16 {
		contenders.Go(func() {
			id := uuid.New()
			var r Reservation
			var err error
			if i%2 == 0 {
				r, err = store.Reserve(ctx, fmt.Sprintf("proxy-contender-%d", i), credential.ID, 100, id)
			} else {
				r, err = store.reserveSNI(ctx, fmt.Sprintf("sni:contender-%d", i), id, ip, 100)
			}
			if err != nil && err.Error() != "quota exhausted" {
				t.Error(err)
			}
			allowances <- r
		})
	}
	contenders.Wait()
	close(allowances)
	var reserved int64
	for r := range allowances {
		reserved += r.Bytes
	}
	if reserved != 1024 {
		t.Fatalf("concurrent nodes reserved %d bytes; want 1024", reserved)
	}
	if _, err := store.reserveSNI(ctx, "sni:fixture", uuid.New(), ip, 1); err == nil {
		t.Fatal("fully reserved limited subscription acquired another edge allowance")
	}
	if _, err := db.Exec(ctx, `DELETE FROM proxy_usage_reservations
		WHERE subscription_id=$1 AND (node_id LIKE 'proxy-contender-%' OR node_id LIKE 'sni:contender-%')`, subscription); err != nil {
		t.Fatal(err)
	}
	sni, err := store.reserveSNI(ctx, "sni:fixture", uuid.New(), ip, 8)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Activate(ctx, "sni:fixture", sni.ID); err != nil {
		t.Fatal(err)
	}
	if err = store.Settle(ctx, "sni:fixture", sni.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	requestID := uuid.New()
	out := make(chan Reservation, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			reservation, err := store.Reserve(ctx, node, credential.ID, 768, requestID)
			if err != nil {
				t.Error(err)
			}
			out <- reservation
		})
	}
	workers.Wait()
	close(out)
	for reservation := range out {
		if reservation.ID != requestID || reservation.Bytes != 768 {
			t.Fatalf("unexpected retried reservation %+v", reservation)
		}
	}
	other, err := store.reserve(ctx, "proxy-second-node", credential.ID, 768, uuid.New(), true, uuid.Nil, uuid.Nil, "")
	if err != nil || other.Bytes != 256 {
		t.Fatalf("remaining reservation %+v: %v", other, err)
	}
	if err := store.Settle(ctx, "proxy-second-node", other.ID, 1, 0); err == nil {
		t.Fatal("unactivated reservation accepted billable usage")
	}
	expire := func(id uuid.UUID) {
		t.Helper()
		if _, err := db.Exec(ctx, "UPDATE proxy_usage_reservations SET expires_at=now()-interval '1 second' WHERE id=$1", id); err != nil {
			t.Fatal(err)
		}
	}
	expire(other.ID)
	if err := store.Activate(ctx, "proxy-second-node", other.ID); err == nil {
		t.Fatal("expired reservation was activated")
	}
	recovered, err := store.reserve(ctx, node, credential.ID, 768, uuid.New(), true, uuid.Nil, uuid.Nil, "")
	if err != nil || recovered.Bytes != 256 {
		t.Fatalf("expired unused allowance was not reclaimed: %+v, %v", recovered, err)
	}
	if err := store.Activate(ctx, "proxy-second-node", recovered.ID); err == nil {
		t.Fatal("other node activated reservation")
	}
	for range 2 {
		if err := store.Activate(ctx, node, recovered.ID); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.reconcile(ctx, user, recovered.ID, 0, 0, "stopped route counter fixture"); err == nil {
		t.Fatal("live reservation could be reconciled")
	}
	expire(recovered.ID)
	if err := store.checkHolds(ctx, HoldPolicy{Age: time.Hour, Count: 1}); err != nil {
		t.Fatal(err)
	}
	var alerted bool
	if err := db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM slack_outbox WHERE event_key LIKE 'bandwidth.holds:%')").Scan(&alerted); err != nil || !alerted {
		t.Fatal("missing hold alert", err)
	}
	rec := httptest.NewRecorder()
	(&Handler{Store: store}).Holds(rec, httptest.NewRequest("GET", "/usage/holds", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), recovered.ID.String()) {
		t.Fatal("hold absent from inspection", rec.Code)
	}
	if _, err := store.reserve(ctx, node, credential.ID, 1, uuid.New(), true, uuid.Nil, uuid.Nil, ""); err == nil {
		t.Fatal("expired activated allowance was reused before reconciliation")
	}
	for range 2 {
		if err := store.reconcile(ctx, user, recovered.ID, 0, 0, "stopped route counter fixture"); err != nil {
			t.Fatal(err)
		}
	}
	var auditor uuid.UUID
	if err := db.QueryRow(ctx, "SELECT reconciled_by FROM proxy_usage_reservations WHERE id=$1", recovered.ID).Scan(&auditor); err != nil || auditor != user {
		t.Fatalf("reconciliation audit missing: %v", err)
	}
	if err := store.Settle(ctx, node, recovered.ID, 1, 0); err == nil {
		t.Fatal("conflicting retry replaced audited settlement")
	}

	session := SessionReport{Protocol: wireProtocol, SessionID: uuid.New(), ReservationID: requestID, ClientIP: "192.0.2.3",
		ConnectedAt: time.Now().UTC().Truncate(time.Microsecond)}
	if err := store.ReportSession(ctx, node, session); err != nil {
		t.Fatal(err)
	}
	ahead := session
	ahead.SessionID = uuid.New()
	ahead.ConnectedAt = time.Now().Add(time.Second).Truncate(time.Microsecond)
	for _, closed := range []bool{false, false, true, true} {
		ahead.Closed = closed
		if err := store.ReportSession(ctx, node, ahead); err != nil {
			t.Fatal(err)
		}
	}
	ahead.SessionID = uuid.New()
	ahead.ConnectedAt = time.Now().Add(time.Minute)
	if err := store.ReportSession(ctx, node, ahead); err != errClockLead {
		t.Fatalf("future report: %v", err)
	}
	var sessionID uuid.UUID
	var protocol string
	if err := db.QueryRow(ctx, "SELECT id,protocol FROM network_sessions WHERE agent_id=$1 AND agent_session_id=$2", node, session.SessionID.String()).Scan(&sessionID, &protocol); err != nil {
		t.Fatal(err)
	}
	expected := wireProtocol
	if expected == "" {
		expected = "tcp"
	}
	if protocol != expected {
		t.Fatalf("session protocol = %s, want %s", protocol, expected)
	}
	repository := networksessions.Repository{DB: db}
	cmd, err := repository.SubmitDisconnect(ctx, sessionID, user, "test targeted disconnect", uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	session.UploadBytes, session.DownloadBytes, session.Closed = 100, 25, true
	if err := store.ReportSession(ctx, node, session); err != nil {
		t.Fatal(err)
	}
	pending, err := repository.PendingForAgent(ctx, node, 10)
	if err != nil || len(pending) != 1 || pending[0].ID != cmd.ID {
		t.Fatalf("pending command after final presence report: %+v, %v", pending, err)
	}
	for i := 0; i < 2; i++ {
		if err := repository.Acknowledge(ctx, node, cmd.ID, networksessions.CommandSucceeded, ""); err != nil {
			t.Fatal(err)
		}
		if err := store.Settle(ctx, node, requestID, 100, 25); err != nil {
			t.Fatal(err)
		}
	}
	var used int64
	if err := db.QueryRow(ctx, "SELECT used_bytes FROM user_subscriptions WHERE id=$1", subscription).Scan(&used); err != nil || used != 125 {
		t.Fatalf("charged %d bytes: %v", used, err)
	}
	if _, err := db.Exec(ctx, "UPDATE user_subscriptions SET unlimited_bandwidth=true,data_limit_bytes=0 WHERE id=$1", subscription); err != nil {
		t.Fatal(err)
	}
	unlimited, err := store.Reserve(ctx, node, credential.ID, 2048, uuid.New())
	if err != nil || !unlimited.Unlimited || unlimited.Bytes != 2048 {
		t.Fatalf("unlimited reservation %+v: %v", unlimited, err)
	}
	if err := store.Settle(ctx, node, unlimited.ID, 1024, 1024); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(ctx, "SELECT used_bytes FROM user_subscriptions WHERE id=$1", subscription).Scan(&used); err != nil || used != 2173 {
		t.Fatalf("charged %d bytes after unlimited usage: %v", used, err)
	}
	var reports, upload, download int64
	if err := db.QueryRow(ctx, `SELECT count(*),sum(upload_bytes)::bigint,sum(download_bytes)::bigint
		FROM traffic_usage_reports WHERE subscription_id=$1 AND source='proxy'`, subscription).Scan(&reports, &upload, &download); err != nil {
		t.Fatal(err)
	}
	if reports != 2 || upload != 1124 || download != 1049 {
		t.Fatalf("unexpected shared usage ledger: %d reports, %d uploaded, %d downloaded", reports, upload, download)
	}
	admin := httptest.NewRecorder()
	(&Handler{Store: store}).AdminNodes(admin, httptest.NewRequest("GET", "/proxy/nodes", nil).WithContext(ctx))
	var nodes []nodeStatus
	if err := json.Unmarshal(admin.Body.Bytes(), &nodes); err != nil || admin.Code != 200 {
		t.Fatalf("admin nodes returned %d: %s (%v)", admin.Code, admin.Body, err)
	}
	found := false
	for _, stats := range nodes {
		if stats.ID == node {
			found = true
			if stats.Sessions != 0 || stats.UploadBytes != upload || stats.DownBytes != download {
				t.Fatalf("unexpected settled admin totals: %+v", stats)
			}
		}
	}
	if !found {
		t.Fatal("accounted node missing from admin statistics")
	}
	if _, err := db.Exec(ctx, "UPDATE user_subscriptions SET expires_at=now()-interval '1 second' WHERE id=$1", subscription); err != nil {
		t.Fatal(err)
	}
	var next uuid.UUID
	if err := db.QueryRow(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,
		duration_days,data_limit_bytes,status)
		VALUES($1,$2,$3,'Proxy integration',0,'USD',1,1024,'confirmed') RETURNING id`, user, plan, code).Scan(&next); err != nil {
		t.Fatal(err)
	}
	grant, err := store.ValidateTicket(ctx, credential.ID)
	if err != nil || grant.SubscriptionID != next {
		t.Fatalf("reserved subscription was not promoted: %+v, %v", grant, err)
	}
	if _, err := db.Exec(ctx, "UPDATE users SET account_status='suspended' WHERE id=$1", user); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ValidateTicket(ctx, credential.ID); err == nil {
		t.Fatal("suspended account renewed its tunnel")
	}
	if _, err := db.Exec(ctx, "UPDATE users SET account_status='active' WHERE id=$1", user); err != nil {
		t.Fatal(err)
	}
	if err := store.Revoke(ctx, user); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Validate(ctx, credential.ID.String(), credential.Password); err == nil {
		t.Fatal("revoked credential was accepted")
	}
}

func verifySharedRouteBudget(t *testing.T, s Store, credential, subscription uuid.UUID, proxyNode, routeAgent string, allocation uuid.UUID, ip string) {
	t.Helper()
	ctx := t.Context()
	if _, err := s.DB.Exec(ctx, "UPDATE user_subscriptions SET data_limit_bytes=100 WHERE id=$1", subscription); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	results := make(chan Reservation, 3)
	for path := range 3 {
		workers.Go(func() {
			id := uuid.New()
			var r Reservation
			var err error
			switch path {
			case 0:
				r, err = s.Reserve(ctx, proxyNode, credential, 40, id)
			case 1:
				r, err = s.reserveSNI(ctx, "sni:strict-fixture", id, ip, 40)
			case 2:
				r, err = s.reserveEdge(ctx, "route:"+routeAgent, id, ip, 40, allocation)
			}
			if err != nil {
				t.Errorf("forwarding path %d reserve: %v", path, err)
			}
			results <- r
		})
	}
	workers.Wait()
	close(results)
	var total int64
	for r := range results {
		total += r.Bytes
	}
	if total != 100 {
		t.Fatalf("combined route, SNI and Proxy reservation = %d, want 100", total)
	}
	if _, err := s.DB.Exec(ctx, "DELETE FROM proxy_usage_reservations WHERE subscription_id=$1 AND requested_bytes=40", subscription); err != nil {
		t.Fatal(err)
	}
	r, err := s.reserveEdge(ctx, "route:"+routeAgent, uuid.New(), ip, 30, allocation)
	if err != nil {
		t.Fatalf("reserve route before generation change: %v", err)
	}
	generationTx, err := s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer generationTx.Rollback(ctx)
	if _, err = generationTx.Exec(ctx, "UPDATE network_route_assignments SET generation=generation+1 WHERE domain=$1", routeAgent+".example"); err != nil {
		t.Fatal(err)
	}
	if _, err = generationTx.Exec(ctx, "UPDATE network_allocations SET generation=generation+1 WHERE id=$1", allocation); err != nil {
		t.Fatal(err)
	}
	if err = generationTx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err = s.Activate(ctx, "route:"+routeAgent, r.ID); err == nil {
		t.Fatal("stale route allocation activated")
	}
	if err = s.Settle(ctx, "route:"+routeAgent, r.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	if _, err = s.DB.Exec(ctx, "UPDATE user_subscriptions SET unlimited_bandwidth=true,data_limit_bytes=0 WHERE id=$1", subscription); err != nil {
		t.Fatal(err)
	}
	r, err = s.reserveEdge(ctx, "route:"+routeAgent, uuid.New(), ip, 30, allocation)
	if err != nil || !r.Unlimited {
		t.Fatalf("unlimited route reservation rejected: %v", err)
	}
	if err = s.Activate(ctx, "route:"+routeAgent, r.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.Settle(ctx, "route:"+routeAgent, r.ID, 70, 30); err != nil {
			t.Fatal(err)
		}
	}
	routeNode := "route:" + routeAgent
	uncertain, err := s.reserveEdge(ctx, routeNode, uuid.New(), ip, 30, allocation)
	if err != nil {
		t.Fatalf("reserve uncertain route: %v", err)
	}
	if err = s.Activate(ctx, routeNode, uncertain.ID); err != nil {
		t.Fatalf("activate uncertain route: %v", err)
	}
	if ok, err := s.settlementReconciled(ctx, routeNode, uncertain.ID); err != nil || ok {
		t.Fatalf("unsettled reservation acknowledged: %t %v", ok, err)
	}
	if _, err = s.DB.Exec(ctx, "UPDATE proxy_usage_reservations SET expires_at=now()-interval '1 second' WHERE id=$1", uncertain.ID); err != nil {
		t.Fatal(err)
	}
	var actor uuid.UUID
	if err = s.DB.QueryRow(ctx, "SELECT user_id FROM user_subscriptions WHERE id=$1", subscription).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = s.reconcile(ctx, actor, uncertain.ID, 10, 5, "isolated origin capture"); err != nil {
			t.Fatalf("reconcile uncertain route: %v", err)
		}
	}
	if ok, err := s.settlementReconciled(ctx, routeNode, uncertain.ID); err != nil || !ok {
		t.Fatalf("audited settlement not acknowledged: %t %v", ok, err)
	}
	if ok, err := s.settlementReconciled(ctx, routeNode+"-other", uncertain.ID); err != nil || ok {
		t.Fatalf("other node received settlement receipt: %t %v", ok, err)
	}
	if ok, err := s.settlementReconciled(ctx, routeNode, r.ID); err != nil || ok {
		t.Fatalf("ordinary settlement received operator receipt: %t %v", ok, err)
	}
	var measured int64
	if err = s.DB.QueryRow(ctx, "SELECT used_bytes FROM user_subscriptions WHERE id=$1", subscription).Scan(&measured); err != nil || measured != 115 {
		t.Fatalf("unlimited route usage = %d, want 115: %v", measured, err)
	}
	if _, err := s.DB.Exec(ctx, "UPDATE user_subscriptions SET data_limit_bytes=1024,unlimited_bandwidth=false,used_bytes=0 WHERE id=$1", subscription); err != nil {
		t.Fatal(err)
	}
}
