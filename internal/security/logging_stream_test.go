package security

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRequestLoggerPreservesSessionStreamFlush(t *testing.T) {
	recorder := httptest.NewRecorder()
	handler := RequestLogger(slog.Default())(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		if _, err := w.Write([]byte("data: {}\n\n")); err != nil {
			t.Fatal(err)
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Fatal(err)
		}
	}))
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/api/v1/me/network/session-stream", nil))
	if !recorder.Flushed || recorder.Code != 200 {
		t.Fatal("session frame was buffered")
	}
}
