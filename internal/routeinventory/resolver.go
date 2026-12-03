package routeinventory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// resolveOriginalAddresses asks DNS Control for a single family of origin
// addresses, bypassing managed DNS policies.
func resolveOriginalAddresses(ctx context.Context, domain, configuredURL, configuredToken string, ipv6 bool) ([]string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(configuredURL), "/")
	token := strings.TrimSpace(configuredToken)
	if baseURL == "" || token == "" {
		return nil, errors.New("network.dns-control-url and network.dns-control-token are required for automatic route DNS")
	}
	payload, _ := json.Marshal(map[string]string{"domain": domain})
	path := "/api/v1/dns/origin-ipv4"
	if ipv6 {
		path = "/api/v1/dns/origin-ipv6"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("DNS Control origin resolution: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("DNS Control origin resolution returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var result struct {
		DestinationIP  string   `json:"destination_ip"`
		DestinationIPs []string `json:"destination_ips"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&result); err != nil {
		return nil, err
	}
	// Older DNS Control versions return only the first address.
	if len(result.DestinationIPs) == 0 {
		result.DestinationIPs = []string{result.DestinationIP}
	}
	for i, address := range result.DestinationIPs {
		ip := net.ParseIP(address)
		if ip == nil || (ip.To4() == nil) != ipv6 {
			return nil, errors.New("DNS Control returned invalid destination IP")
		}
		result.DestinationIPs[i] = ip.String()
	}
	return result.DestinationIPs, nil
}
