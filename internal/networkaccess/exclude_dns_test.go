package networkaccess

import "testing"

func TestExcludedFallbackAliases(t *testing.T) {
	got := excludeDNS([]string{"[2001:0db8::1]:53", "::ffff:192.0.2.1", "192.0.2.1:53", "192.0.2.2"}, []string{"192.0.2.1", "2001:db8::1"})
	if len(got) != 1 || got[0] != "192.0.2.2" {
		t.Fatal(got)
	}
}
