package networkentitlement

import "testing"

func TestConnectionModeValid(t *testing.T) {
	for _, mode := range []ConnectionMode{ConnectionModeGaming, ConnectionModeDeveloper, ConnectionModeProxy} {
		if !mode.Valid() {
			t.Fatalf("expected mode %q to be valid", mode)
		}
	}
	for _, mode := range []ConnectionMode{"", "invalid", "GAMING", "fast", "smart", "streaming"} {
		if mode.Valid() {
			t.Fatalf("expected mode %q to be invalid", mode)
		}
	}
}
