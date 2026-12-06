package networksessions

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"backend/internal/requestcontext"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestUserStatusRequiresAuthentication(t *testing.T) {
	r := &Repository{}
	for name, handler := range map[string]http.HandlerFunc{"status": r.UserStatusHandler, "stream": r.UserStatusStream} {
		t.Run(name, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler(w, httptest.NewRequest(http.MethodGet, "/", nil))
			if w.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401, got %d", w.Code)
			}
		})
	}
}

func TestUserStatusEmptyAccountIntegration(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := &Repository{DB: pool}
	ctx = requestcontext.WithUserID(ctx, uuid.New())
	req := httptest.NewRequest(http.MethodGet, "/", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	r.UserStatusHandler(w, req)
	var status UserStatus
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil || status.OnlineSessions != 0 || status.LastAdminDisconnectAt != nil {
		t.Fatalf("unexpected status: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("missing cache protection")
	}
	streamCtx, stop := context.WithCancel(ctx)
	defer stop()
	sw := &cancelOnFlush{ResponseRecorder: httptest.NewRecorder(), cancel: stop}
	r.UserStatusStream(sw, req.WithContext(streamCtx))
	if sw.Code != 200 || sw.Header().Get("Content-Type") != "text/event-stream" || sw.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("unexpected stream response: %d %v", sw.Code, sw.Header())
	}
	if !strings.HasPrefix(sw.Body.String(), "data: ") || !strings.HasSuffix(sw.Body.String(), "\n\n") || !sw.Flushed {
		t.Fatalf("invalid SSE frame: %q", sw.Body.String())
	}
}

type cancelOnFlush struct {
	*httptest.ResponseRecorder
	cancel context.CancelFunc
}

func (w *cancelOnFlush) Flush() {
	w.ResponseRecorder.Flush()
	w.cancel()
}
