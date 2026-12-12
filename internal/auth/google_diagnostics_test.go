package auth

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGoogleCallbackDiagnostics(t *testing.T) {
	for _, reason := range []string{"missing_flow_cookie", "state_mismatch"} {
		var log bytes.Buffer
		h := NewGoogleAuthHandler(nil, nil, slog.New(slog.NewJSONHandler(&log, nil)), "https://app.example.com", "", "", "", true)
		r := httptest.NewRequest(http.MethodGet, googleCallbackPath+"?code=private-code&state=private-state", nil)
		if reason == "state_mismatch" {
			r.AddCookie(&http.Cookie{Name: h.flowCookieName(), Value: "private-cookie"})
		}
		w := httptest.NewRecorder()
		h.Callback(w, r)
		if w.Code != http.StatusSeeOther || !strings.Contains(w.Header().Get("Location"), "googleError=1") || !strings.Contains(log.String(), reason) || strings.Contains(log.String(), "private-") {
			t.Errorf("unexpected rejection or unsafe diagnostics for %s", reason)
		}
	}
}
