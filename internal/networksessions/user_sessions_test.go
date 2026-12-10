package networksessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"backend/internal/requestcontext"
)

func userSessionRouter(r *Repository) *chi.Mux {
	router := chi.NewRouter()
	router.Get("/session-history", r.UserHistoryHandler)
	router.Get("/sessions", r.UserSessionsHandler)
	router.Post("/sessions/{sessionID}/disconnect", r.UserDisconnectHandler)
	router.Get("/disconnect-commands/{commandID}", r.UserCommandHandler)
	return router
}

func sessionRequest(ctx context.Context, router http.Handler, user uuid.UUID, method, path, key string) *httptest.ResponseRecorder {
	if user != uuid.Nil {
		ctx = requestcontext.WithUserID(ctx, user)
	}
	req := httptest.NewRequest(method, path, nil).WithContext(ctx)
	req.Header.Set("Idempotency-Key", key)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func requireSessionStatus(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("want HTTP %d and no-store, got %d: %s", status, rec.Code, rec.Body.String())
	}
}

func TestUserSessionManagementAuthenticationAndRangeValidation(t *testing.T) {
	router := userSessionRouter(&Repository{})
	id := uuid.NewString()
	for _, path := range []string{"/session-history", "/sessions", "/disconnect-commands/" + id} {
		requireSessionStatus(t, sessionRequest(context.Background(), router, uuid.Nil, http.MethodGet, path, ""), http.StatusUnauthorized)
	}
	requireSessionStatus(t, sessionRequest(context.Background(), router, uuid.Nil, http.MethodPost, "/sessions/"+id+"/disconnect", id), http.StatusUnauthorized)
	requireSessionStatus(t, sessionRequest(context.Background(), router, uuid.New(), http.MethodGet, "/session-history?range=31d", ""), http.StatusBadRequest)
	requireSessionStatus(t, sessionRequest(context.Background(), router, uuid.New(), http.MethodPost, "/sessions/"+id+"/disconnect", ""), http.StatusBadRequest)
}

func verifyObservedSessions(t *testing.T, ctx context.Context, r *Repository, owner, subscription uuid.UUID, agent, ip string) {
	t.Helper()
	_, err := r.DB.Exec(ctx, `
		INSERT INTO network_sessions(agent_id,agent_session_id,user_id,subscription_id,client_ip,mode,protocol,connected_at,last_activity_at,last_report_at,state,disconnected_at)
		VALUES($1,'expired-heartbeat',$2,$3,$4,'sni','tcp',now()-interval '2 minutes',now()-interval '2 minutes',now()-interval '46 seconds','online',NULL),
		      ($1,'disconnected-heartbeat',$2,$3,$4,'sni','tcp',now()-interval '2 minutes',now()-interval '2 minutes',now(),'disconnected',now())
	`, agent, owner, subscription, ip)
	if err != nil {
		t.Fatal(err)
	}
	var zeroAt time.Time
	err = r.DB.QueryRow(ctx, `INSERT INTO network_session_observations(observed_at)
		VALUES (date_bin('30 seconds', now(), TIMESTAMPTZ 'epoch')-interval '10 minutes') RETURNING observed_at`).Scan(&zeroAt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		// The package uses one isolated CI database and no observation worker.
		if _, err := r.DB.Exec(context.Background(), `DELETE FROM network_session_observations
			WHERE observed_at=$1 OR observed_at IN (SELECT observed_at FROM network_session_observation_counts WHERE user_id=$2)`, zeroAt, owner); err != nil {
			t.Error(err)
		}
	}()
	if err := r.recordObservation(ctx); err != nil {
		t.Fatal(err)
	}
	router := userSessionRouter(r)
	for _, selected := range []string{"24h", "7d", "30d"} {
		var history sessionHistory
		rec := sessionRequest(ctx, router, owner, http.MethodGet, "/session-history?range="+selected, "")
		requireSessionStatus(t, rec, http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &history); err != nil {
			t.Fatal(err)
		}
		period := historyRanges[selected]
		if len(history.Points) != period.bucketCount || history.BucketSeconds != period.bucketSeconds ||
			history.Peak == nil || *history.Peak != 2 || history.Average == nil || *history.Average != 1 {
			t.Fatalf("%s: wrong history bounds or statistics", selected)
		}
		var missing, zero, overlap bool
		for _, point := range history.Points {
			if point.At.Location() != time.UTC {
				t.Fatal("timestamp not UTC")
			}
			missing = missing || point.Count == nil && point.Observations == 0
			zero = zero || point.Count != nil && *point.Count == 0 && point.Observations > 0
			overlap = overlap || point.Count != nil && *point.Count == 2 && point.Observations > 0
		}
		if !missing || !overlap || selected == "24h" && !zero {
			t.Fatalf("%s: missing observations, confirmed zero or overlapping sessions were not distinguished", selected)
		}
	}
	other := uuid.New()
	rec := sessionRequest(ctx, router, other, http.MethodGet, "/session-history", "")
	requireSessionStatus(t, rec, http.StatusOK)
	var history sessionHistory
	if err := json.Unmarshal(rec.Body.Bytes(), &history); err != nil || history.Peak == nil || *history.Peak != 0 {
		t.Fatalf("another account's sessions appeared in history: %v", err)
	}
	for user, want := range map[uuid.UUID]int{owner: 2, other: 0} {
		rec := sessionRequest(ctx, router, user, http.MethodGet, "/sessions", "")
		requireSessionStatus(t, rec, http.StatusOK)
		var data struct{ Items []activeSession }
		if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil || len(data.Items) != want {
			t.Fatalf("want %d sessions: %s (%v)", want, rec.Body.String(), err)
		}
	}
}

func verifyOwnerDisconnect(t *testing.T, ctx context.Context, r *Repository, owner, session uuid.UUID, agent string, originalAdminDisconnect time.Time) {
	t.Helper()
	router := userSessionRouter(r)
	other := uuid.New()
	path := "/sessions/" + session.String() + "/disconnect"
	key := uuid.NewString()
	requireSessionStatus(t, sessionRequest(ctx, router, other, http.MethodPost, path, key), http.StatusNotFound)
	rec := sessionRequest(ctx, router, owner, http.MethodPost, path, key)
	requireSessionStatus(t, rec, http.StatusAccepted)
	var command userCommand
	if err := json.Unmarshal(rec.Body.Bytes(), &command); err != nil || command.Status != CommandPending {
		t.Fatalf("expected a pending command: %s (%v)", rec.Body.String(), err)
	}
	commandPath := "/disconnect-commands/" + command.ID.String()
	requireSessionStatus(t, sessionRequest(ctx, router, other, http.MethodGet, commandPath, ""), http.StatusNotFound)
	requireSessionStatus(t, sessionRequest(ctx, router, owner, http.MethodPost, path, uuid.NewString()), http.StatusConflict)

	if err := r.Acknowledge(ctx, agent, command.ID, CommandFailed, "test_failure"); err != nil {
		t.Fatal(err)
	}
	rec = sessionRequest(ctx, router, owner, http.MethodGet, commandPath, "")
	requireSessionStatus(t, rec, http.StatusOK)
	if err := json.Unmarshal(rec.Body.Bytes(), &command); err != nil || command.Status != CommandFailed {
		t.Fatalf("expected a failed command: %s (%v)", rec.Body.String(), err)
	}
	key = uuid.NewString()
	rec = sessionRequest(ctx, router, owner, http.MethodPost, path, key)
	requireSessionStatus(t, rec, http.StatusAccepted)
	if err := json.Unmarshal(rec.Body.Bytes(), &command); err != nil || command.Status != CommandPending {
		t.Fatalf("expected a new pending command: %s (%v)", rec.Body.String(), err)
	}
	if err := r.Acknowledge(ctx, agent, command.ID, CommandSucceeded, ""); err != nil {
		t.Fatal(err)
	}
	rec = sessionRequest(ctx, router, owner, http.MethodPost, path, key)
	requireSessionStatus(t, rec, http.StatusAccepted)
	var retry userCommand
	if err := json.Unmarshal(rec.Body.Bytes(), &retry); err != nil || retry.ID != command.ID || retry.Status != CommandSucceeded {
		t.Fatalf("wrong idempotent retry: %s (%v)", rec.Body.String(), err)
	}
	status, err := r.userStatus(ctx, owner)
	if err != nil || status.LastAdminDisconnectAt == nil || !status.LastAdminDisconnectAt.Equal(originalAdminDisconnect) {
		t.Fatalf("owner disconnect changed admin status: %+v (%v)", status, err)
	}
	var entitlementActive bool
	if err := r.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM network_entitlements WHERE user_id=$1 AND status='active')`, owner).Scan(&entitlementActive); err != nil || !entitlementActive {
		t.Fatalf("targeted disconnect changed entitlement: %v", err)
	}
}
