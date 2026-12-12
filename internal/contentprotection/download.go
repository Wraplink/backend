package contentprotection

import (
	"backend/protection"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Approved URLs come only from the operator. Admin requests select an ID.
type Sources map[string]string

func ParseSources(raw string) (Sources, error) {
	urls := Sources{}
	if raw == "" {
		return urls, nil
	}
	if json.Unmarshal([]byte(raw), &urls) != nil || urls == nil || len(urls) > 32 {
		return nil, protection.ErrInvalid
	}
	id := regexp.MustCompile("^[a-z0-9_-]{1,48}$")
	for key, value := range urls {
		u, e := url.Parse(value)
		if e != nil || len(value) > 2048 || !id.MatchString(key) || u.Scheme != "https" || u.User != nil || u.Host != u.Hostname() || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			return nil, protection.ErrInvalid
		}
		if name, e := protection.Normalize(u.Hostname()); e != nil || name != u.Hostname() {
			return nil, protection.ErrInvalid
		}
	}
	return urls, nil
}

var reserved = []netip.Prefix{}

func init() {
	for _, s := range strings.Fields("0.0.0.0/8 100.64.0.0/10 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 2001::/23 2001:db8::/32 2002::/16 3fff::/20") {
		reserved = append(reserved, netip.MustParsePrefix(s))
	}
}
func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && ip.As16()[0]>>5 != 1 {
		return false
	}
	for _, prefix := range reserved {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, e := net.SplitHostPort(addr)
	if e != nil || port != "443" {
		return nil, protection.ErrInvalid
	}
	ips, e := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if e != nil || len(ips) == 0 || len(ips) > 32 {
		return nil, protection.ErrInvalid
	}
	for _, ip := range ips {
		if !public(ip) {
			return nil, protection.ErrInvalid
		}
	}
	d := net.Dialer{Timeout: 4 * time.Second}
	for _, ip := range ips {
		c, e := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if e == nil {
			return c, nil
		}
	}
	return nil, errors.New("source unreachable")
}

type download struct {
	data           []byte
	etag, modified string
	unchanged      bool
}

func fetch(ctx context.Context, endpoint, etag, modified string) (download, error) {
	client := http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{DialContext: dial, DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32768}}
	req, e := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if e != nil {
		return download{}, e
	}
	req.Header.Set("Accept-Encoding", "identity")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if modified != "" {
		req.Header.Set("If-Modified-Since", modified)
	}
	resp, e := client.Do(req)
	if e != nil {
		return download{}, e
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 && (etag != "" || modified != "") {
		return download{unchanged: true}, nil
	}
	encoding := resp.Header.Get("Content-Encoding")
	if resp.StatusCode != 200 || resp.ContentLength > protection.MaxBytes || encoding != "" && encoding != "identity" {
		return download{}, protection.ErrInvalid
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, protection.MaxBytes+1))
	if e != nil || len(b) > protection.MaxBytes {
		return download{}, protection.ErrInvalid
	}
	return download{data: b, etag: resp.Header.Get("ETag"), modified: resp.Header.Get("Last-Modified")}, nil
}
