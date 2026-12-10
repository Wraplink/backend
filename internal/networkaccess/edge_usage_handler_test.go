package networkaccess

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStrictQuotaRejectsLegacyUsageReports(t *testing.T) {
	handler := &Handler{usageIngestKey: "test-usage-key"}
	for _, test := range []struct {
		strict string
		key    string
		status int
	}{
		{"false", "test-usage-key", http.StatusBadRequest},
		{"true", "test-usage-key", http.StatusUpgradeRequired},
		{"true", "wrong", http.StatusUnauthorized},
	} {
		t.Setenv("WRAPLINK_REQUIRE_SHARED_EDGE_QUOTA", test.strict)
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/api/v1/internal/network/usage", strings.NewReader("{"))
		request.Header.Set("X-Network-Control-Key", test.key)
		handler.IngestEdgeUsage(recorder, request)
		if recorder.Code != test.status {
			t.Fatalf("strict quota=%s: got %d, want %d", test.strict, recorder.Code, test.status)
		}
	}
}
