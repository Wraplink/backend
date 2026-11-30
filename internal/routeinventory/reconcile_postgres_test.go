package routeinventory

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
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
	exec("INSERT INTO network_agent_health(id) VALUES ($1)", id)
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
