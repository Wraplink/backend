package routeinventory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestReconcileKeepsCurrentDNSDestination(t *testing.T) {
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

	id := uuid.NewString()
	domain := id + ".example"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO network_agent_health(id, route_capacity) VALUES ($1, 1)", id)
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", id)
	exec("INSERT INTO network_route_agent_ips(agent_id, public_ip, last_seen_at) VALUES ($1, '198.51.100.246', now())", id)
	defer db.Exec(context.Background(), "DELETE FROM network_route_agent_ips WHERE agent_id=$1", id)
	exec(`INSERT INTO network_domain_policies(domain, mode, route) VALUES ($1,'route','{"protocol":"tcp"}')`, domain)
	defer db.Exec(context.Background(), "DELETE FROM network_domain_policies WHERE domain=$1", domain)
	defer db.Exec(context.Background(), "DELETE FROM network_route_assignments WHERE domain=$1", domain)
	exec(`INSERT INTO network_route_assignments(domain, agent_ip_id, destination_ip, protocol, state)
		SELECT $1, id, '192.0.2.2', 'tcp', 'active' FROM network_route_agent_ips WHERE agent_id=$2`, domain, id)

	for _, tc := range []struct {
		name               string
		response           map[string]any
		destination, state string
		generation         int64
	}{
		{"rotated answers", map[string]any{"destination_ip": "192.0.2.1", "destination_ips": []string{"192.0.2.1", "192.0.2.2"}}, "192.0.2.2", "active", 1},
		{"removed destination", map[string]any{"destination_ip": "192.0.2.1", "destination_ips": []string{"192.0.2.1"}}, "192.0.2.1", "pending", 2},
		{"legacy response", map[string]any{"destination_ip": "192.0.2.1"}, "192.0.2.1", "pending", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(tc.response)
			}))
			defer server.Close()
			if err := Reconcile(ctx, db, time.Minute, server.URL, "test"); err != nil {
				t.Fatal(err)
			}
			var destination, state string
			var generation int64
			err := db.QueryRow(ctx, "SELECT host(destination_ip), state, generation FROM network_route_assignments WHERE domain=$1", domain).Scan(&destination, &state, &generation)
			if err != nil {
				t.Fatal(err)
			}
			if destination != tc.destination || state != tc.state || generation != tc.generation {
				t.Fatalf("assignment = %s/%s/%d, want %s/%s/%d", destination, state, generation, tc.destination, tc.state, tc.generation)
			}
		})
	}
}

func TestReconcileAllocatesIPv6Route(t *testing.T) {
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

	id := uuid.NewString()
	domain := id + ".example"
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO network_agent_health(id, route_capacity) VALUES ($1, 1)", id)
	defer db.Exec(context.Background(), "DELETE FROM network_agent_health WHERE id=$1", id)
	exec("INSERT INTO network_route_agent_ips(agent_id, public_ip, last_seen_at) VALUES ($1, '192.0.2.100', now()), ($1, '2001:db8::100', now())", id)
	defer db.Exec(context.Background(), "DELETE FROM network_route_agent_ips WHERE agent_id=$1", id)
	exec(`INSERT INTO network_domain_policies(domain, mode, route) VALUES ($1,'route','{"protocol":"tcp_udp"}')`, domain)
	defer db.Exec(context.Background(), "DELETE FROM network_domain_policies WHERE domain=$1", domain)
	defer db.Exec(context.Background(), "DELETE FROM network_route_assignments WHERE domain=$1", domain)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/dns/origin-ipv6" {
			http.Error(w, "no A records", http.StatusBadGateway)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"destination_ips": []string{"2001:db8::200"}})
	}))
	defer server.Close()
	if err := Reconcile(ctx, db, time.Minute, server.URL, "test"); err != nil {
		t.Fatal(err)
	}

	var address, destination, state string
	err = db.QueryRow(ctx, `SELECT host(i.public_ip), host(a.destination_ip), a.state
 FROM network_route_assignments a JOIN network_route_agent_ips i ON i.id = a.agent_ip_id
 WHERE a.domain=$1`, domain).Scan(&address, &destination, &state)
	if err != nil {
		t.Fatal(err)
	}
	if address != "2001:db8::100" || destination != "2001:db8::200" || state != "pending" {
		t.Fatalf("unexpected assignment %s to %s (%s)", address, destination, state)
	}
	handler := Handler{DB: db, ControlKey: "test", OfflineAfter: time.Minute, DNSControlURL: server.URL, DNSControlToken: "test"}
	assertVisible := func(want bool) {
		t.Helper()
		response := httptest.NewRecorder()
		handler.AdminInventory(response, httptest.NewRequest(http.MethodGet, "/", nil))
		if response.Code != http.StatusOK || strings.Contains(response.Body.String(), "2001:db8::100") != want {
			t.Fatalf("inventory visibility (wanted %t): %d %s", want, response.Code, response.Body)
		}
	}
	assertVisible(true)
	exec("UPDATE network_agent_health SET route_capacity=0 WHERE id=$1", id)
	assertVisible(false)
	exec("UPDATE network_agent_health SET route_capacity=1 WHERE id=$1", id)

	request := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"agentId":"`+id+`","publicIps":[]}`))
	request.Header.Set("X-Network-Control-Key", "test")
	response := httptest.NewRecorder()
	handler.RegisterInventory(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("withdraw inventory: %d %s", response.Code, response.Body)
	}
	assertVisible(false)
	var count int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM network_route_assignments WHERE domain=$1", domain).Scan(&count); err != nil || count != 0 {
		t.Fatalf("withdrawn address still assigned: count=%d error=%v", count, err)
	}

}
