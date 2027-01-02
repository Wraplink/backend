package proxycredentials

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"backend/internal/requestcontext"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestValidEndpointIPv4(t *testing.T) {
	for _, ip := range []string{"1.1.1.1", "8.8.8.8"} {
		if !ValidEndpointIPv4(ip, 8080) {
			t.Errorf("rejected public IPv4 %s", ip)
		}
	}
	for _, ip := range []string{"", "example.com", "1.1.1.1/32", "1.1.1.1:8080", "127.0.0.1",
		"10.0.0.1", "169.254.169.254", "100.64.1.1", "198.18.1.1", "203.0.113.1",
		"224.0.0.1", "240.0.0.1", "::ffff:1.1.1.1", "2001:4860::1"} {
		if ValidEndpointIPv4(ip, 8080) {
			t.Errorf("accepted %q as a public IPv4", ip)
		}
	}
	if !ValidEndpointIPv4("", 0) || ValidEndpointIPv4("10.0.0.1", 0) {
		t.Fatal("TLS-only endpoints may omit IPv4 but must validate explicit addresses")
	}
}

func TestProxyNodeIPv4EndpointsPostgres(t *testing.T) {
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
	first := "proxy-" + uuid.NewString()
	second := "proxy-" + uuid.NewString()
	legacy := "proxy-" + uuid.NewString()
	for _, node := range []string{first, second, legacy} {
		if err := store.RegisterNode(ctx, node, "test", 16, 8080, 1081); err != nil {
			t.Fatal(err)
		}
		enableTestNode(t, store, node)
		defer pool.Exec(ctx, "DELETE FROM network_agent_health WHERE id=$1", node)
	}

	h := Handler{Store: store, Endpoints: []NodeEndpoint{
		{ID: first, Host: "first.example", PublicIPv4: "1.1.1.1", HTTPPort: 8080, SOCKSPort: 1080, HTTPSPort: 8443},
		{ID: legacy, Host: "legacy.example", SOCKSPort: 1080, HTTPSPort: 8443},
	}}
	routes := chi.NewRouter()
	routes.Put("/{nodeID}", h.AdminUpdateNode)
	update := func(node, ip string, want int) {
		t.Helper()
		raw, _ := json.Marshal(NodeEndpoint{Host: "second.example", PublicIPv4: ip, HTTPPort: 8080, SOCKSPort: 1080, HTTPSPort: 8443})
		res := httptest.NewRecorder()
		routes.ServeHTTP(res, httptest.NewRequest(http.MethodPut, "/"+node, bytes.NewReader(raw)))
		if res.Code != want {
			t.Fatalf("admin update %s returned %d, want %d: %s", ip, res.Code, want, res.Body)
		}
	}
	update(second, "100.64.0.1", http.StatusBadRequest)
	update(second, "8.8.8.8", http.StatusNoContent)
	update(second, "9.9.9.9", http.StatusNoContent)
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(requestcontext.WithUserID(ctx, uuid.New()))
	w := httptest.NewRecorder()
	h.Nodes(w, req)
	var nodes []nodeStatus
	if err := json.Unmarshal(w.Body.Bytes(), &nodes); err != nil || len(nodes) != 3 || w.Code != http.StatusOK {
		t.Fatalf("unexpected endpoint response %d: %s", w.Code, w.Body)
	}
	expected := map[string]string{first: "1.1.1.1", second: "9.9.9.9", legacy: ""}
	for _, node := range nodes {
		if node.PublicIPv4 != expected[node.ID] || node.HTTPReady != (node.ID != legacy) ||
			node.Host == "" || node.HTTPSPort != 8443 || node.SOCKSPort != 1080 || node.SOCKS5Ready != (node.ID != legacy) {
			t.Errorf("wrong endpoint: %+v", node)
		}
		delete(expected, node.ID)
	}
	if len(expected) != 0 {
		t.Fatalf("missing endpoints: %v", expected)
	}
}

// Exercise registration before preparing a validated fixture for data-plane tests.
func enableTestNode(t *testing.T, s Store, id string) {
	t.Helper()
	var disabled bool
	var validation string
	if err := s.DB.QueryRow(t.Context(), "SELECT proxy_disabled,validation FROM network_agent_health WHERE id=$1", id).Scan(&disabled, &validation); err != nil {
		t.Fatal(err)
	}
	if validation == "passed" && !disabled {
		return
	}
	if !disabled || validation != "pending" {
		t.Fatal("unexpected initial registration", disabled, validation)
	}
	if _, err := s.DB.Exec(t.Context(), "UPDATE network_agent_health SET proxy_disabled=false,validation='passed' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
}
