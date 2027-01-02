package proxycredentials

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"backend/internal/dnsregistry"
	"backend/internal/networkentitlement"
	"backend/internal/requestcontext"
	"backend/internal/security"
	"github.com/go-chi/chi/v5"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestProxyIPLifecyclePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := Store{DB: pool}
	repo := networkentitlement.NewRepository(pool)
	trusted, err := security.NewTrustedProxy([]string{"127.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	connection := networkentitlement.NewHandler(networkentitlement.NewService(repo), trusted, "")
	node, second := "proxy-"+uuid.NewString(), "proxy-"+uuid.NewString()
	tokens := map[string]string{node: strings.Repeat("a", 32), second: strings.Repeat("b", 32)}
	handler := Handler{Store: store, NodeTokens: tokens}
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{node, second} {
		if err := store.RegisterNode(ctx, id, "test", 16, 8080); err != nil {
			t.Fatal(err)
		}
		enableTestNode(t, store, id)
		defer pool.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", id)
	}
	stop := testPoll(store, node)
	defer stop()
	plan, first, competitor, subscription, secondSub := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	defer pool.Exec(context.Background(), "DELETE FROM plans WHERE id=$1", plan)
	defer pool.Exec(context.Background(), "DELETE FROM users WHERE id=ANY($1)", []uuid.UUID{first, competitor})
	defer pool.Exec(context.Background(), "DELETE FROM network_sessions WHERE agent_id=ANY($1)", []string{node, second})
	exec(`INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes)
		VALUES($1,$2,'IP proxy',0,'USD',1,1024)`, plan, plan.String())
	for i, user := range []uuid.UUID{first, competitor} {
		sub := []uuid.UUID{subscription, secondSub}[i]
		exec(`INSERT INTO users(id,email,full_name,account_status,email_verified) VALUES($1,$2,'IP Proxy','active',true)`, user, user.String()+"@example.invalid")
		exec(`INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at)
			VALUES($1,$2,$3,$4,'IP proxy',0,'USD',1,1024,'active',now(),now()+interval '1 day')`, sub, user, plan, plan.String())
		if err := repo.SetMode(ctx, user, networkentitlement.ConnectionModeProxy); err != nil {
			t.Fatal(err)
		}
	}
	var section [6]string
	for i := range section {
		section[i] = fmt.Sprintf("%x", first[i*2:i*2+2])
	}
	ip := netip.MustParseAddr("2001:4860:" + strings.Join(section[:], ":"))
	activate := func(user uuid.UUID) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/", nil)
		r.URL.RawQuery = "proxyNode=" + node + "&proxyProtocol=tls"
		r.RemoteAddr = "127.0.0.1:7777"
		r.Header.Set("X-Forwarded-For", ip.String())
		r = r.WithContext(requestcontext.WithUserID(r.Context(), user))
		w := httptest.NewRecorder()
		connection.Activate(w, r)
		return w
	}
	listener := "tls"
	authIP := func(nodeID, address string, want int) Grant {
		t.Helper()
		raw, _ := json.Marshal(map[string]string{"node_id": nodeID, "client_ip": address, "authorization": "session-ip", "listener": listener})
		r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(raw))
		r.Header.Set("Authorization", "Bearer "+tokens[nodeID])
		w := httptest.NewRecorder()
		handler.Authenticate(w, r)
		if w.Code != want {
			t.Fatalf("node authentication %d, want %d: %s", w.Code, want, w.Body)
		}
		var grant Grant
		if want == http.StatusOK && json.NewDecoder(w.Body).Decode(&grant) != nil {
			t.Fatal("invalid grant response")
		}
		return grant
	}
	authIP(node, ip.String(), http.StatusUnauthorized)
	requests := make(chan *httptest.ResponseRecorder, 2)
	var group sync.WaitGroup
	for _, user := range []uuid.UUID{first, competitor} {
		group.Go(func() { requests <- activate(user) })
	}
	group.Wait()
	close(requests)
	count := map[int]int{}
	for result := range requests {
		count[result.Code]++
		if result.Code == http.StatusConflict && !strings.Contains(result.Body.String(), "CLIENT_IP_IN_USE") {
			t.Fatal(result.Body)
		}
	}
	if count[http.StatusOK] != 1 || count[http.StatusConflict] != 1 {
		t.Fatalf("concurrent activation responses: %v", count)
	}
	for _, listener = range []string{"", "http", "plain", "https"} {
		authIP(node, ip.String(), http.StatusUnauthorized)
	}
	listener = "tls"
	grant := authIP(node, ip.String(), http.StatusOK)
	if _, err := store.checkTicket(ctx, node, grant.TunnelID, grant.Ticket); err != nil {
		t.Fatal(err)
	}
	if grant.UserID == competitor {
		first, competitor = competitor, first
		subscription, secondSub = secondSub, subscription
	}
	if grant.UserID != first || grant.SubscriptionID != subscription {
		t.Fatalf("wrong network owner: %+v", grant)
	}
	authIP(second, ip.String(), http.StatusUnauthorized)
	authIP(node, "192.0.2.1", http.StatusUnauthorized)

	// Even a 100 ms overrun of the IP idle limit invalidates the grant.
	exec("UPDATE network_entitlements SET last_activity_at=now()-interval '120 minutes 100 milliseconds' WHERE subscription_id=$1", subscription)
	authIP(node, ip.String(), http.StatusUnauthorized)
	if _, err := store.renewTicket(ctx, node, grant.TunnelID, grant.Ticket); err == nil {
		t.Fatal("session skew tolerance extended IP authorization")
	}
	exec("UPDATE network_entitlements SET last_activity_at=now() WHERE subscription_id=$1", subscription)

	// A shared SNI reservation already holds part of this subscription's quota.
	sni, err := store.reserveSNI(ctx, "sni:"+node, uuid.New(), ip.String(), 768)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := store.reserve(ctx, node, grant.CredentialID, 1024, uuid.New(), true, grant.TunnelID, subscription, grant.Ticket)
	if err != nil || proxy.Bytes != 256 {
		t.Fatalf("shared reservation: %+v %v", proxy, err)
	}
	if err := store.Activate(ctx, node, proxy.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.Deactivate(ctx, first); err != nil {
		t.Fatal(err)
	}
	authIP(node, ip.String(), http.StatusUnauthorized)
	if _, err := store.renewTicket(ctx, node, grant.TunnelID, grant.Ticket); err == nil {
		t.Fatal("revoked tunnel renewed on second node")
	}
	if err := store.Activate(ctx, node, proxy.ID); err == nil {
		t.Fatal("activated a revoked allowance")
	}
	for range 2 {
		if err := store.Settle(ctx, node, proxy.ID, 60, 40); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Settle(ctx, "sni:"+node, sni.ID, 0, 0); err != nil {
		t.Fatal(err)
	}
	var used int64
	if err := pool.QueryRow(ctx, "SELECT used_bytes FROM user_subscriptions WHERE id=$1", subscription).Scan(&used); err != nil || used != 100 {
		t.Fatalf("settled usage = %d, %v", used, err)
	}
	if result := activate(first); result.Code != http.StatusOK {
		t.Fatalf("reconnect: %d %v", result.Code, result.Body)
	}
	renewed := authIP(node, ip.String(), http.StatusOK)
	if renewed.CredentialID == grant.CredentialID {
		t.Fatal("reconnect reused a revoked authorization")
	}
	exec("UPDATE users SET account_status='suspended' WHERE id=$1", first)
	authIP(node, ip.String(), http.StatusUnauthorized)
	exec("UPDATE users SET account_status='active' WHERE id=$1", first)
	exec("UPDATE user_subscriptions SET used_bytes=data_limit_bytes WHERE id=$1", subscription)
	authIP(node, ip.String(), http.StatusUnauthorized)
	exec("UPDATE user_subscriptions SET unlimited_bandwidth=true, data_limit_bytes=0, status='active' WHERE id=$1", subscription)
	if result := activate(first); result.Code != http.StatusOK {
		t.Fatalf("connect with unlimited plan: %d %v", result.Code, result.Body)
	}
	unlimited := authIP(node, ip.String(), http.StatusOK)
	allowance, err := store.reserve(ctx, node, unlimited.CredentialID, 2048, uuid.New(), true, unlimited.TunnelID, subscription, unlimited.Ticket)
	if err != nil || !allowance.Unlimited || allowance.Bytes != 2048 {
		t.Fatalf("unlimited allowance: %+v %v", allowance, err)
	}
	if err := store.Activate(ctx, node, allowance.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Settle(ctx, node, allowance.ID, 2048, 0); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, "SELECT used_bytes FROM user_subscriptions WHERE id=$1", subscription).Scan(&used); err != nil || used != 3072 {
		t.Fatalf("unlimited usage = %d, %v", used, err)
	}
	router := chi.NewRouter()
	router.Put("/{type}/{id}", dnsregistry.NewHandler(dnsregistry.NewStore(), "test", time.Minute, pool).NodeStatus)
	defer pool.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", node)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("PUT", "/proxy/"+node, strings.NewReader(`{"enabled":false}`)).WithContext(requestcontext.WithUserID(ctx, first)))
	if w.Code != 202 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if _, err := store.checkTicket(ctx, node, unlimited.TunnelID, unlimited.Ticket); err == nil {
		t.Fatal("disabled ticket accepted")
	}
	exec("INSERT INTO proxy_node_endpoints(node_id,host,http_port,https_port,socks_port) VALUES($1,'proxy.example',0,443,1080)", second)
	if err := store.recoverBindings(ctx, second); err != nil {
		t.Fatal(err)
	}
	authIP(node, ip.String(), http.StatusUnauthorized)
	authIP(second, ip.String(), http.StatusUnauthorized)
	ids, err := store.pending(ctx, second)
	if err != nil || len(ids) != 1 {
		t.Fatal(err, ids)
	}
	if err := store.apply(ctx, second, ids); err != nil {
		t.Fatal(err)
	}
	authIP(second, ip.String(), http.StatusOK)
	exec("UPDATE user_subscriptions SET expires_at=now() WHERE id=$1", subscription)
	authIP(second, ip.String(), http.StatusUnauthorized)
	if _, err := repo.Activate(ctx, first, ip.AsSlice(), uuid.Nil, networkentitlement.ProxySelection{Node: second, Protocol: "tls"}); !errors.Is(err, networkentitlement.ErrNoUsableSubscription) {
		t.Fatalf("expired activation: %v", err)
	}
}

func testPoll(s Store, node string) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(25 * time.Millisecond):
				ids, err := s.pending(ctx, node)
				if err == nil && len(ids) > 0 {
					_ = s.apply(ctx, node, ids)
				}
			}
		}
	}()
	return func() { cancel(); <-done }
}
