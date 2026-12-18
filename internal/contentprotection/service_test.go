package contentprotection

import (
	"backend/internal/requestcontext"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestSources(t *testing.T) {
	for _, url := range []string{"http://example.test", "https://127.0.0.1", "https://user@example.com", "https://example.com:8888", "https://example.com/?secret=x"} {
		if _, e := ParseSources(fmt.Sprintf(`{"test":%q}`, url)); e == nil {
			t.Error(url)
		}
	}
	for _, raw := range []string{"127.0.0.1", "::ffff:10.1.1.1", "fc00::1", "169.254.169.254", "::1", "2001:db8::1", "100.64.1.1", "64:ff9b::a00:1"} {
		if public(netip.MustParseAddr(raw)) {
			t.Error(raw)
		}
	}
	if !public(netip.MustParseAddr("2606:4700:4700::1111")) {
		t.Fatal("public")
	}
}

func TestLifecycle(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires disposable PostgreSQL")
	}
	ctx := t.Context()
	cfg, e := pgxpool.ParseConfig(dsn)
	if e != nil {
		t.Fatal(e)
	}
	schema := "cp_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	exec := func(sql string) {
		t.Helper()
		if _, e := db.Exec(ctx, sql); e != nil {
			t.Fatal(e)
		}
	}
	exec("CREATE SCHEMA " + schema)
	defer db.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
	migration := func(name, direction string) {
		b, e := os.ReadFile("../../migrations/" + name + "." + direction + ".sql")
		if e != nil {
			t.Fatal(e)
		}
		exec(string(b))
	}
	for _, name := range []string{"000131_content_protection", "000136_social"} {
		migration(name, "up")
		migration(name, "down")
		migration(name, "up")
	}
	sources, e := ParseSources(`{"fixture":"https://list.example.test/feed"}`)
	if e != nil {
		t.Fatal(e)
	}
	s := Service{DB: db, Key: "fixture", Sources: sources}
	call := func(handler http.HandlerFunc, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r = r.WithContext(requestcontext.WithUserID(ctx, uuid.New()))
		if path != "/unauthorized" {
			r.Header.Set("X-Network-Control-Key", "fixture")
		}
		w := httptest.NewRecorder()
		handler(w, r)
		if w.Code != status {
			t.Fatalf("%s %d expected %d: %s", path, w.Code, status, w.Body.String())
		}
		return w.Body.String()
	}
	call(s.Node, "/unauthorized", "", 401)
	call(s.Ack, "/", `{"schema":1,"kind":"proxy","id":"fixture","generation":1,"blocked":2,"social":{"proxy:telegram":2}}`, 204)
	var report struct {
		Nodes []struct{ Social map[string]int64 }
	}
	if json.Unmarshal([]byte(call(s.Status, "/", "", 200)), &report) != nil || len(report.Nodes) != 1 || report.Nodes[0].Social["proxy:telegram"] != 2 {
		t.Fatal(report)
	}
	call(s.Change("settings"), "/", `{"generation":1,"settings":{"enabled":true,"modes":{"proxy":{"social":["linkedin"]}}}}`, 400)
	if !strings.Contains(call(s.Node, "/", "", 200), "false") {
		t.Fatal("enabled")
	}
	call(s.Change("settings"), "/", `{"generation":1,"settings":{"enabled":true,"modes":{"proxy":{"adult":true}}}}`, 400)
	call(s.Change("source"), "/", `{"generation":1,"source":"fixture","interval_minutes":360}`, 200)
	call(s.Change("sync"), "/", `{"generation":1}`, 409)
	sync := func(content string) {
		exec("UPDATE content_protection SET next_check=now()")
		s.download = func(_ context.Context, _, etag, _ string) (download, error) {
			if content == "304" {
				if etag != "good" {
					t.Fatal("validator changed")
				}
				return download{unchanged: true}, nil
			}
			return download{data: []byte(content), etag: "good"}, nil
		}
		if e := s.sync(ctx); e != nil {
			t.Fatal(e)
		}
	}
	sync("a.test\nb.test")
	call(s.Change("settings"), "/", `{"generation":3,"settings":{"enabled":true,"modes":{"proxy":{"social":["telegram"],"adult":true}}}}`, 200)
	for _, bad := range []string{"", "x..test", "a.test\nb.test\nc.test\nd.test\ne.test", "304"} {
		sync(bad)
		if call(s.Node, "/?artifact=1", "", 200) != "a.test\nb.test\n" {
			t.Fatal("lost snapshot")
		}
	}
	sync("b.test\nc.test")
	call(s.Change("rollback"), "/", `{"generation":5,"snapshot":1}`, 200)
	var v struct {
		Generation int
		Source     string
		Active     int `json:"active_id"`
	}
	if json.Unmarshal([]byte(call(s.Status, "/", "", 200)), &v) != nil || v.Generation != 6 || v.Source != "" || v.Active != 1 {
		t.Fatal(v)
	}
	exec("UPDATE content_snapshots SET artifact='corrupt' WHERE id=1")
	call(s.Node, "/?artifact=1", "", 503)
	call(s.Change("settings"), "/", `{"generation":6,"settings":{"enabled":false,"modes":{}}}`, 200)
}
