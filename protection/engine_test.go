package protection

import (
	"sync"

	"testing"
)

func TestEngine(t *testing.T) {
	b, n, e := Compile([]byte("EXAMPLE.com.\nexample.com\nBücher.de\n# test\n"))
	if e != nil || n != 2 || string(b) != "example.com\nxn--bcher-kva.de\n" {
		t.Fatal(string(b), e)
	}
	for _, bad := range []string{"", "# empty", "com", "co.uk", "127.0.0.1", "::1", "bad..test", "*.test", "-test.com", "foo.com..", "example.com\nhttps://bad.test", "a b.test", "test\x00.com"} {
		if _, _, e := Compile([]byte(bad)); e == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, e := Load(b, Digest([]byte("bad"))); e == nil {
		t.Fatal("corrupt")
	}
	idx, e := Load(b, Digest(b))
	if e != nil {
		t.Fatal(e)
	}
	cfg := Settings{Enabled: true, Modes: map[string]Mode{"gaming": {Adult: true, Allow: []string{"ok.example.com"}, Deny: []string{"bad.ok.example.com"}}}}
	if _, e := Build(1, cfg, nil); e == nil {
		t.Fatal("missing snapshot")
	}
	snap, e := Build(1, cfg, idx)
	if e != nil {
		t.Fatal(e)
	}
	for host, want := range map[string]Decision{"Bücher.de": Adult, "a.EXAMPLE.COM.": Adult, "example.com": Adult, "notexample.com": Pass, "ok.example.com": Pass, "bad.ok.example.com": CustomDeny, "x..com": Invalid} {
		if got := snap.Decide("gaming", host); got != want {
			t.Errorf("%s got %v", host, got)
		}
		if snap.Decide("developer", host) != Pass {
			t.Fatal("mode leak")
		}
	}
	cfg.Enabled = false
	off, e := Build(2, cfg, nil)
	if e != nil || off.Decide("gaming", "bad.ok.example.com") != Pass {
		t.Fatal(e)
	}
	var store Store
	if store.Replace(snap) != nil {
		t.Fatal("initial")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			for range 1000 {
				v := store.Current().Decide("gaming", "example.com")
				if v != Pass && v != Adult {
					t.Error(v)
					return
				}
			}
		})
	}
	if store.Replace(off) != nil || store.Replace(snap) == nil {
		t.Fatal("version")
	}
	wg.Wait()
}
