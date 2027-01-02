package dnsregistry

import (
	"backend/internal/proxycredentials"
	"backend/internal/requestcontext"
	"context"
	"github.com/go-chi/chi/v5"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRegistrationQuarantine(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires disposable postgres")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := NewHandler(NewStore(), "test", time.Minute, db)
	call := func(t *testing.T, fn http.HandlerFunc, body string) {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("X-Network-Control-Key", "test")
		w := httptest.NewRecorder()
		fn(w, r)
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, kind := range []string{"edge", "dns", "proxy"} {
		t.Run(kind, func(t *testing.T) {
			id := kind + "-" + uuid.NewString()
			query := "SELECT proxy_disabled,validation FROM network_agent_health WHERE id=$1"
			if kind == "dns" {
				query = "SELECT disabled,validation FROM network_dns_admin WHERE id=$1"
			}
			defer db.Exec(ctx, "DELETE FROM network_agent_health WHERE id=$1", id)
			defer db.Exec(ctx, "DELETE FROM network_dns_admin WHERE id=$1", id)
			register := func() {
				switch kind {
				case "dns":
					call(t, h.Register, `{"id":"`+id+`","addresses":["192.0.2.93"]}`)
				case "edge":
					call(t, h.RegisterAgent, `{"agent_id":"`+id+`","capacity":{"sni":5}}`)
					call(t, h.HeartbeatAgent, `{"agent_id":"`+id+`"}`)
				case "proxy":
					e := (proxycredentials.Store{DB: db}).RegisterNode(ctx, id, "test", 2)
					if e != nil {
						t.Fatal(e)
					}
				}
			}
			check := func(disabled bool, validation string) {
				register()
				var d bool
				var v string
				if e := db.QueryRow(ctx, query, id).Scan(&d, &v); e != nil || d != disabled || v != validation {
					t.Fatal(e, d, v)
				}
				if kind == "edge" && disabled {
					leases, err := PollAllocations(ctx, db, id, 1, 0, time.Minute)
					if err != nil || len(leases) > 0 {
						t.Fatal("disabled allocation")
					}
				}
			}
			router := chi.NewRouter()
			router.Put("/{type}/{id}", h.NodeStatus)
			actor := requestcontext.WithUserID(ctx, uuid.New())
			defer db.Exec(ctx, "DELETE FROM network_validation_events WHERE node_id=$1", id)
			defer db.Exec(ctx, "DELETE FROM network_node_events WHERE node_id=$1", id)
			put := func(body string, want int) {
				w := httptest.NewRecorder()
				router.ServeHTTP(w, httptest.NewRequest("PUT", "/"+kind+"/"+id, strings.NewReader(body)).WithContext(actor))
				if w.Code != want {
					t.Fatalf("%s: %d %s", body, w.Code, w.Body)
				}
			}
			register()
			check(true, "pending")
			put(`{"enabled":true}`, 409)
			put(`{"validation":"failed"}`, 200)
			check(true, "failed")
			put(`{"enabled":true}`, 409)
			put(`{"validation":"passed"}`, 200)
			check(true, "passed")
			put(`{"enabled":true}`, 202)
			check(false, "passed")
			put(`{"enabled":false}`, 202)
			check(true, "passed")
		})
	}
}
