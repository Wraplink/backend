package routeinventory

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"
)

type gamingTarget struct {
	Kind     string `json:"kind"`
	TargetIP string `json:"targetIp"`
	Domain   string `json:"domain"`
	AgentID  string `json:"agentId"`
}

func gamingTargetAllowed(raw, kind, ip, domain, agent string) (bool, error) {
	var targets []gamingTarget
	if len(raw) > 65536 || json.Unmarshal([]byte(raw), &targets) != nil || len(targets) == 0 || len(targets) > 256 {
		return false, fmt.Errorf("invalid monitoring target configuration")
	}
	for _, target := range targets {
		addr := net.ParseIP(target.TargetIP)
		if addr != nil && target.Kind == kind && addr.String() == ip &&
			strings.ToLower(strings.TrimSuffix(strings.TrimSpace(target.Domain), ".")) == domain &&
			strings.TrimSpace(target.AgentID) == agent {
			return true, nil
		}
	}
	return false, nil
}
