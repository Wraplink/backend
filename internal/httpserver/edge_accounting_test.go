package httpserver

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"backend/internal/networksessions"
	"backend/internal/proxycredentials"
	"github.com/go-chi/chi/v5"
)

func TestEdgeAccountingWithoutProxy(t *testing.T) {
	for _, proxy := range []*proxycredentials.Handler{nil, {}} {
		r := chi.NewRouter()
		ledger := registerEdgeAccounting(r, proxy, &networksessions.AgentHandler{Repository: &networksessions.Repository{}})
		if ledger == nil || (proxy != nil && ledger != proxy) {
			t.Fatal("missing or replaced ledger")
		}
		for _, path := range []string{"sni-bandwidth", "route-bandwidth"} {
			for _, action := range []string{"reserve", "activate", "settle", "reconciled"} {
				w := httptest.NewRecorder()
				r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/internal/network/"+path+"/"+action, nil))
				if w.Code != 401 {
					t.Errorf("%s/%s returned %d", path, action, w.Code)
				}
			}
		}
	}
}
