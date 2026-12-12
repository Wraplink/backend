package auth

import (
	"net/http"
	"testing"
	"time"
	"net"
)

func TestGoogleHTTPProxyConfiguration(t *testing.T) {
	h := NewGoogleAuthHandler(nil, nil, nil, "", "", "", "", false)
	if err := h.ConfigureHTTPProxy("", "", ""); err != nil {
		t.Fatal(err)
	}
	if h.client.Transport != nil || h.client.Timeout != 5*time.Second {
		t.Fatal("default client behavior changed")
	}
	if err := h.ConfigureHTTPProxy("true", "socks5h://proxy.example.com:1080", ""); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest("GET", "https://oauth2.googleapis.com", nil)
	tr := h.client.Transport.(*http.Transport)
	u, err := tr.Proxy(req)
	if err != nil || u.String() != "socks5h://proxy.example.com:1080" || h.client.Timeout != 30*time.Second {
		t.Fatal("proxy or timeout not configured")
	}
	if tr.TLSClientConfig != nil && tr.TLSClientConfig.InsecureSkipVerify {
		t.Fatal("TLS verification disabled")
	}
}

func TestGoogleHTTPProxyInvalid(t *testing.T) {
	for _, tc := range [][3]string{
		{"invalid", "", ""},
		{"true", "", ""},
		{"true", "http://proxy.example.com:1080", ""},
		{"true", "socks5://proxy.example.com", ""},
		{"false", "", "-1s"},
	} {
		h := NewGoogleAuthHandler(nil, nil, nil, "", "", "", "", false)
		if err := h.ConfigureHTTPProxy(tc[0], tc[1], tc[2]); err == nil {
			t.Errorf("expected invalid configuration: %v", tc)
		}
	}
}

func TestGoogleHTTPProxyUnavailable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	h := NewGoogleAuthHandler(nil, nil, nil, "", "", "", "", false)
	if err := h.ConfigureHTTPProxy("true", "socks5h://"+addr, "1s"); err != nil {
		t.Fatal(err)
	}
	resp, err := h.client.Get("https://oauth2.googleapis.com")
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("unavailable proxy must fail")
	}
}
