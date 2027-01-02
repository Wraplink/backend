package networkaccess

import (
	"backend/internal/dnsregistry"
	"context"
	"math"
	"net/netip"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	defaultUsageDays = 30
	maxUsageDays     = 90
	maxBatchSize     = 500
)

type Service struct {
	repository             *Repository
	connection             ConnectionDetails
	dnsControls            *dnsregistry.Store
	dnsControlOfflineAfter time.Duration
}

func NewService(
	repository *Repository,
	connection ConnectionDetails,
	dnsControls *dnsregistry.Store,
	dnsControlOfflineAfter time.Duration,
) *Service {
	if repository == nil {
		panic("networkaccess: nil repository")
	}

	return &Service{
		repository:             repository,
		connection:             connection,
		dnsControls:            dnsControls,
		dnsControlOfflineAfter: dnsControlOfflineAfter,
	}
}

func (s *Service) Access(
	ctx context.Context,
	userID uuid.UUID,
) (*AccessInfo, error) {
	state, err := s.repository.CurrentAccess(ctx, userID)
	if err != nil {
		return nil, err
	}

	remaining := state.DataLimitBytes - state.UsedBytes
	if remaining < 0 {
		remaining = 0
	}

	result := &AccessInfo{
		SubscriptionID:     state.ID,
		PlanCode:           state.PlanCode,
		Status:             accessStatus(state, time.Now()),
		DataLimitBytes:     state.DataLimitBytes,
		UnlimitedBandwidth: state.UnlimitedBandwidth,
		UsedBytes:          state.UsedBytes,
		RemainingBytes:     remaining,
		StartsAt:           *state.StartsAt,
		ExpiresAt:          *state.ExpiresAt,
	}

	connection := s.connection
	connection.DNSServers = append([]string(nil), s.connection.DNSServers...)
	if s.dnsControls != nil {
		registeredDNS := s.dnsControls.SelectAddresses(2, s.dnsControlOfflineAfter)
		var blocked []string
		if err := s.repository.db.QueryRow(ctx, `SELECT ARRAY(SELECT unnest(addresses) FROM network_dns_admin WHERE disabled OR NOT network_node_synced('dns',id))`).Scan(&blocked); err != nil {
			return nil, err
		}
		connection.DNSServers = excludeDNS(connection.DNSServers, blocked)
		registeredDNS = excludeDNS(registeredDNS, blocked)
		result.DNSRegistryReady = len(registeredDNS) > 0
		connection.DNSServers = mergeDNSServers(
			registeredDNS,
			connection.DNSServers,
			2,
		)
	}

	result.Readiness = assessConnectionReadiness(result.Status, result.DNSRegistryReady)
	// Agent capacity is independent of DNS-only access and is not client verification.
	sniReady, routeReady, agentErr := s.repository.AgentCapacity(ctx, s.dnsControlOfflineAfter)
	if agentErr == nil {
		result.Readiness.SNIReady = sniReady
		result.Readiness.RouteReady = routeReady
		result.Readiness.AgentReady = sniReady || routeReady
	}

	if len(connection.DNSServers) > 0 || connection.Proxy != nil {
		result.Connection = &connection
	}

	return result, nil
}

// assessConnectionReadiness deliberately does not infer client connectivity from heartbeats.
func assessConnectionReadiness(status string, dnsReady bool) ConnectionReadiness {
	result := ConnectionReadiness{DNSReady: dnsReady, AccessReady: status == AccessStatusActive}
	switch {
	case !result.AccessReady:
		result.Reason = "ACCESS_NOT_ACTIVE"
	case !dnsReady:
		result.Reason = "DNS_CONTROL_UNAVAILABLE"
	default:
		result.Reason = "CLIENT_CONNECTIVITY_UNVERIFIED"
	}
	return result
}

func (s *Service) Usage(
	ctx context.Context,
	userID uuid.UUID,
	days int,
) (*UsageSummary, error) {
	state, err := s.repository.CurrentAccess(ctx, userID)
	if err != nil {
		return nil, err
	}

	days = normalizeUsageDays(days)
	daily, err := s.repository.DailyUsage(ctx, state.ID, days)
	if err != nil {
		return nil, err
	}

	remaining := state.DataLimitBytes - state.UsedBytes
	if remaining < 0 {
		remaining = 0
	}

	percent := 0.0
	if !state.UnlimitedBandwidth && state.DataLimitBytes > 0 {
		percent = (float64(state.UsedBytes) / float64(state.DataLimitBytes)) * 100
	}

	return &UsageSummary{
		SubscriptionID:     state.ID,
		PlanCode:           state.PlanCode,
		Status:             accessStatus(state, time.Now()),
		DataLimitBytes:     state.DataLimitBytes,
		UnlimitedBandwidth: state.UnlimitedBandwidth,
		UsedBytes:          state.UsedBytes,
		RemainingBytes:     remaining,
		PercentUsed:        percent,
		StartsAt:           *state.StartsAt,
		ExpiresAt:          *state.ExpiresAt,
		Daily:              daily,
	}, nil
}

func (s *Service) Ingest(
	ctx context.Context,
	request IngestRequest,
) (*IngestResponse, error) {
	if len(request.Reports) == 0 || len(request.Reports) > maxBatchSize {
		return nil, ErrInvalidReport
	}

	results := make([]UsageReportResult, 0, len(request.Reports))
	for _, report := range request.Reports {
		report = normalizeReport(report)
		if err := validateReport(report); err != nil {
			return nil, err
		}

		result, err := s.repository.ApplyUsageReport(ctx, report)
		if err != nil {
			return nil, err
		}
		results = append(results, *result)
	}

	return &IngestResponse{Results: results}, nil
}

func mergeDNSServers(primary, fallback []string, limit int) []string {
	if limit <= 0 {
		return nil
	}
	result := make([]string, 0, limit)
	seen := make(map[string]struct{})
	appendValues := func(values []string) {
		for _, value := range values {
			value = strings.TrimSpace(value)
			if value == "" || len(result) >= limit {
				continue
			}
			if _, exists := seen[value]; exists {
				continue
			}
			seen[value] = struct{}{}
			result = append(result, value)
		}
	}
	appendValues(primary)
	appendValues(fallback)
	return result
}

func normalizeReport(report UsageReport) UsageReport {
	report.ReportID = strings.TrimSpace(report.ReportID)
	report.Source = strings.TrimSpace(report.Source)
	if report.Source == "" {
		report.Source = "edge"
	}
	if report.ReportedAt.IsZero() {
		report.ReportedAt = time.Now().UTC()
	}
	return report
}

func validateReport(report UsageReport) error {
	if report.ReportID == "" || len(report.ReportID) > 160 {
		return ErrInvalidReport
	}
	if report.SubscriptionID == uuid.Nil {
		return ErrInvalidReport
	}
	if report.Source == "" || len(report.Source) > 80 {
		return ErrInvalidReport
	}
	if report.UploadBytes < 0 || report.DownloadBytes < 0 {
		return ErrInvalidReport
	}
	if report.UploadBytes == 0 && report.DownloadBytes == 0 {
		return ErrInvalidReport
	}
	if report.UploadBytes > math.MaxInt64-report.DownloadBytes {
		return ErrInvalidReport
	}
	if report.ReportedAt.After(time.Now().Add(10 * time.Minute)) {
		return ErrInvalidReport
	}
	return nil
}

func normalizeUsageDays(days int) int {
	if days <= 0 {
		return defaultUsageDays
	}
	if days > maxUsageDays {
		return maxUsageDays
	}
	return days
}

func excludeDNS(servers, blocked []string) []string {
	denied := make(map[netip.Addr]bool)
	for _, ip := range blocked {
		if a, err := netip.ParseAddr(ip); err == nil {
			denied[a.Unmap()] = true
		}
	}
	result := make([]string, 0, len(servers))
	for _, server := range servers {
		host := strings.TrimSpace(server)
		addr, _ := netip.ParseAddr(strings.Trim(host, "[]"))
		if endpoint, err := netip.ParseAddrPort(host); err == nil {
			addr = endpoint.Addr()
		}
		if !denied[addr.WithZone("").Unmap()] {
			result = append(result, server)
		}
	}
	return result
}
