package dnsregistry

import (
	"encoding/json"
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestGamingStrategyInput(t *testing.T) {
	for body, want := range map[string]int{`{}`: 400, `{"strategy":"all"}`: 400, `{"strategy":"selective","extra":true}`: 400, `{"strategy":"hijack_all"}{}`: 400, `{"strategy":"selective"}`: 503, `{"strategy":"hijack_all"}`: 503} {
		w := httptest.NewRecorder()
		new(Handler).PutGamingStrategy(w, httptest.NewRequest("PUT", "/", strings.NewReader(body)))
		if w.Code != want {
			t.Errorf("%s: got %d", body, w.Code)
		}
	}
}

func TestGamingStrategySnapshotPostgres(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable migrated PostgreSQL")
	}
	db, err := pgxpool.New(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := NewHandler(NewStore(), "test-key", time.Minute, db)
	var original string
	if err := db.QueryRow(t.Context(), "SELECT gaming_dns_strategy FROM network_domain_policy_revision WHERE singleton").Scan(&original); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(t.Context(), "UPDATE network_domain_policy_revision SET gaming_dns_strategy=$1,revision=revision+1 WHERE singleton", original); err != nil {
			t.Error(err)
		}
	}()
	for _, strategy := range []string{"hijack_all", "selective"} {
		w := httptest.NewRecorder()
		h.PutGamingStrategy(w, httptest.NewRequest("PUT", "/", strings.NewReader(`{"strategy":"`+strategy+`"}`)))
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("X-Network-Control-Key", "test-key")
		w = httptest.NewRecorder()
		h.SnapshotPolicies(w, req)
		var snapshot struct {
			Strategy string `json:"gaming_dns_strategy"`
			Revision int64  `json:"revision"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &snapshot) != nil || snapshot.Strategy != strategy || snapshot.Revision == 0 {
			t.Fatal(w.Body.String())
		}
	}
}
