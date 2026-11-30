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

// resolveOriginalIPv4s asks DNS Control to resolve the original A records.
// Backend deployments behind a firewall never contact public DNS directly.
// DNS Control's origin endpoint bypasses WrapLink's managed DNS policies.
func resolveOriginalIPv4s(ctx context.Context, domain, configuredURL, configuredToken string) ([]string, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(configuredURL), "/")
	token := strings.TrimSpace(configuredToken)
	if baseURL == "" || token == "" {
		return nil, errors.New("network.dns-control-url and network.dns-control-token are required for automatic route DNS")
	}
	payload, _ := json.Marshal(map[string]string{"domain": domain})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/v1/dns/origin-ipv4", bytes.NewReader(payload))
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
		if ip == nil || ip.To4() == nil {
			return nil, errors.New("DNS Control returned invalid destination IPv4")
		}
		result.DestinationIPs[i] = ip.To4().String()
	}
	return result.DestinationIPs, nil
}
