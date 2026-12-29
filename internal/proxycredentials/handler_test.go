package proxycredentials

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInvalidNode(t *testing.T) {
	h := &Handler{NodeTokens: map[string]string{"node": strings.Repeat("a", 32)}}
	for _, body := range []string{`{}`, `{"node_id":"other","username":"u","password":"p"}`, `{"node_id":"node","username":"u","password":"p"}`, `{"node_id":"node"} {}`} {
		r := httptest.NewRequest("POST", "/", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+strings.Repeat("b", 32))
		w := httptest.NewRecorder()
		h.Authenticate(w, r)
		if w.Code != 401 {
			t.Fatalf("unexpected response %d", w.Code)
		}
	}
}
