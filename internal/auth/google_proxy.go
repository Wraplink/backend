package auth

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// ConfigureHTTPProxy configures only the Google OAuth client before serving requests.
func (h *GoogleAuthHandler) ConfigureHTTPProxy(enabled, proxyURL, timeout string) error {
	active := false
	var err error
	if strings.TrimSpace(enabled) != "" {
		active, err = strconv.ParseBool(strings.TrimSpace(enabled))
		if err != nil {
			return fmt.Errorf("invalid GOOGLE_OAUTH_PROXY_ENABLED")
		}
	}
	duration := h.client.Timeout
	if active {
		duration = 30 * time.Second
	}
	if strings.TrimSpace(timeout) != "" {
		duration, err = time.ParseDuration(strings.TrimSpace(timeout))
		if err != nil || duration <= 0 {
			return fmt.Errorf("invalid GOOGLE_OAUTH_HTTP_TIMEOUT")
		}
	}
	if active {
		u, err := url.Parse(strings.TrimSpace(proxyURL))
		if err != nil || u.Hostname() == "" || u.Port() == "" ||
			(u.Scheme != "socks5" && u.Scheme != "socks5h") ||
			u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return fmt.Errorf("invalid GOOGLE_OAUTH_PROXY_URL: expected SOCKS5 proxy URL")
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = http.ProxyURL(u)
		h.client.Transport = transport
	}
	h.client.Timeout = duration
	return nil
}
