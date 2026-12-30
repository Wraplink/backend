package networkentitlement

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

var (
	ErrNoUsableSubscription  = errors.New("no usable subscription")
	ErrEntitlementNotFound   = errors.New("network entitlement not found")
	ErrProxyUnavailable     = errors.New("no IP-authorizing proxy node is available")
	ErrClientIPInUse         = errors.New("client IP is already in use")
	ErrInvalidClientIP       = errors.New("invalid client IP")
	ErrInvalidConnectionMode = errors.New("invalid connection mode")
)

// ConnectionMode selects a client mode. Gaming fallback is a separate domain policy setting.
type ConnectionMode string

const (
	ConnectionModeGaming    ConnectionMode = "gaming"
	ConnectionModeDeveloper ConnectionMode = "developer"
 ConnectionModeProxy ConnectionMode = "proxy"
)

func (m ConnectionMode) Valid() bool {
	switch m {
	case ConnectionModeGaming, ConnectionModeDeveloper, ConnectionModeProxy:
		return true
	default:
		return false
	}
}

type ModeResponse struct {
	Mode ConnectionMode `json:"mode"`
}

type Entitlement struct {
    ProxyProtocol string `json:"proxyProtocol,omitempty"`
    ProxyNode string `json:"proxyNode,omitempty"`
	ID             uuid.UUID      `json:"id"`
	SubscriptionID uuid.UUID      `json:"subscriptionId"`
	ClientIP       string         `json:"clientIp"`
	Status         string         `json:"status"`
	PlanCode       string         `json:"planCode"`
	ConnectionMode ConnectionMode `json:"connectionMode"`
	DataLimitBytes int64          `json:"dataLimitBytes"`
 UnlimitedBandwidth bool `json:"unlimitedBandwidth"`
	UsedBytes      int64          `json:"usedBytes"`
	RemainingBytes int64          `json:"remainingBytes"`
	StartsAt       time.Time      `json:"startsAt"`
	ExpiresAt      time.Time      `json:"expiresAt"`
	ActivatedAt    time.Time      `json:"activatedAt"`
}

type SnapshotItem struct {
	EntitlementID  uuid.UUID      `json:"entitlementId"`
	UserID         uuid.UUID      `json:"userId"`
	SubscriptionID uuid.UUID      `json:"subscriptionId"`
	ClientIP       string         `json:"clientIp"`
	PlanCode       string         `json:"planCode"`
	ConnectionMode ConnectionMode `json:"connectionMode"`
	DataLimitBytes int64          `json:"dataLimitBytes"`
 UnlimitedBandwidth bool `json:"unlimitedBandwidth"`
	UsedBytes      int64          `json:"usedBytes"`
	RemainingBytes int64          `json:"remainingBytes"`
	ExpiresAt      time.Time      `json:"expiresAt"`
}

type Snapshot struct {
	GeneratedAt  time.Time      `json:"generatedAt"`
	Entitlements []SnapshotItem `json:"entitlements"`
}
