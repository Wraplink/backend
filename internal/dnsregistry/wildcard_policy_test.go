package dnsregistry

import "testing"

func TestWildcardPolicyValidation(t *testing.T) {
	for _, tc := range []struct {
		domain, mode, ip string
		want bool
	}{
		{"*.stun.playstation.net", "normal", "", true},
		{"stun.*.playstation.net", "normal", "", true},
		{"*.example.com", "block", "", true},
		{"*.example.com", "specific_ip", "192.0.2.1", true},
		{"*.example.com", "hijack", "", false},
		{"*.example.com", "route", "", false},
		{"*", "normal", "", false},
		{"*.*", "normal", "", false},
		{"stun*.example.com", "normal", "", false},
		{"*..example.com", "normal", "", false},
		{"*.bad-.com", "normal", "", false},
		{"example.com", "hijack", "", true},
	} {
		if got := validPolicy(DomainPolicy{Domain: tc.domain, Mode: tc.mode, SpecificIP: tc.ip}); got != tc.want {
			t.Errorf("%s (%s): got %v want %v", tc.domain, tc.mode, got, tc.want)
		}
	}
}
