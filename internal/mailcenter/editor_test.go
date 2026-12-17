package mailcenter

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMailboxValidation(t *testing.T) {
	t.Setenv("MAIL_DOMAINS", "example.test")
	t.Setenv("SMTP_FROM", "no-reply@example.test")
	h := new(Handler)
	for _, tt := range []struct{ fields, code string }{
		{`"quota":0`, "invalid_quota"},
		{`"quota":1.5`, "invalid_quota"},
		{`"quota":-1`, "invalid_quota"},
		{`"quota":9007199254740992`, "invalid_quota"},
		{`"aliases":["one@example.test"]`, "duplicate_alias"},
		{`"aliases":["no-reply@example.test"]`, "invalid_alias"},
		{`"forward":"one@example.test"`, "invalid_forward"},
		{`"grants":[{"user":"bad"}]`, "invalid_admin"},
		{`"grants":[{"user":"00000000-0000-4000-8000-000000000001"},{"user":"00000000-0000-4000-8000-000000000001","send":true}]`, "duplicate_admin"},
	} {
		t.Run(tt.code, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/", strings.NewReader(`{"address":"one@example.test","quota":1073741824,`+tt.fields+`}`))
			w := httptest.NewRecorder()
			h.save(w, r)
			var result struct{ Code string }
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || w.Code != 400 || result.Code != tt.code {
				t.Fatalf("got %d %s", w.Code, w.Body)
			}
		})
	}
}
