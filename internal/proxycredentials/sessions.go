package proxycredentials

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"net/netip"
	"time"
)

// Only the edge-reported connection time gets a skew allowance. Ticket,
// quota, subscription and authorization deadlines remain server-controlled.
const maxSessionClockLead = 2 * time.Second

var errInvalidReport = errors.New("invalid session report")
var errClockLead = errors.New("proxy session clock ahead")
var errReportRejected = errors.New("session report rejected")

type SessionReport struct {
	Protocol                   string `json:"protocol,omitempty"`
	SessionID                  uuid.UUID
	ReservationID              uuid.UUID
	ClientIP                   string
	ConnectedAt                time.Time
	LastActivityAt             *time.Time
	UploadBytes, DownloadBytes int64
	Closed                     bool
}

// ReportSession derives ownership from the node-bound accounting reservation.
// Counters are cumulative per tunnel and do not deduct bandwidth a second time.
func (s Store) ReportSession(ctx context.Context, node string, v SessionReport) error {
	if v.Protocol == "" {
		v.Protocol = "tcp"
	}
	if v.Protocol != "tcp" && v.Protocol != "udp" {
		return errInvalidReport
	}
	ip, err := netip.ParseAddr(v.ClientIP)
	if err != nil || ip.Zone() != "" || node == "" || v.SessionID == uuid.Nil || v.ReservationID == uuid.Nil || v.UploadBytes < 0 || v.DownloadBytes < 0 || v.ConnectedAt.IsZero() {
		return errInvalidReport
	}
	if v.LastActivityAt != nil && v.LastActivityAt.After(time.Now().Add(maxSessionClockLead)) {
		return errClockLead
	}
	if v.ConnectedAt.After(time.Now().Add(maxSessionClockLead)) {
		return errClockLead
	}
	var reported int
	err = s.DB.QueryRow(ctx, `WITH reported AS (INSERT INTO network_sessions(agent_id,agent_session_id,user_id,subscription_id,client_ip,mode,protocol,connected_at,last_activity_at,last_report_at,upload_bytes,download_bytes,state,disconnected_at,proxy_credential_id)
 SELECT r.node_id,$2,c.user_id,r.subscription_id,$3::inet,'proxy',$9,$4,GREATEST(COALESCE($10::timestamptz,now()),$4::timestamptz),now(),$5,$6,
 CASE WHEN $7 THEN 'disconnected' ELSE 'online' END,CASE WHEN $7 THEN GREATEST(now(),$4::timestamptz) ELSE NULL END,c.id
 FROM proxy_usage_reservations r JOIN proxy_credentials c ON c.id=r.credential_id
 JOIN user_subscriptions sub ON sub.id=r.subscription_id AND sub.user_id=c.user_id
 JOIN users u ON u.id=c.user_id
 WHERE r.node_id=$1 AND r.id=$8 AND (r.tunnel_id IS NULL OR r.tunnel_id::text=$2) AND (c.entitlement_id IS NULL OR EXISTS (SELECT 1 FROM network_entitlements e
 WHERE e.id=c.entitlement_id AND e.client_ip=$3::inet))
 AND ($7 OR ((c.proxy_node_id=$1 AND EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a
 WHERE a.id=c.id AND a.subscription_id=sub.id)) AND c.revoked_at IS NULL AND u.account_status='active' AND sub.status='active' AND sub.starts_at<=now() AND sub.expires_at>now() AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)))
 ON CONFLICT(agent_id,agent_session_id) DO UPDATE SET last_activity_at=CASE WHEN EXCLUDED.upload_bytes>network_sessions.upload_bytes OR EXCLUDED.download_bytes>network_sessions.download_bytes THEN GREATEST(network_sessions.last_activity_at,EXCLUDED.last_activity_at) ELSE network_sessions.last_activity_at END,last_report_at=GREATEST(network_sessions.last_report_at,now()),upload_bytes=EXCLUDED.upload_bytes,download_bytes=EXCLUDED.download_bytes,state=EXCLUDED.state,disconnected_at=COALESCE(network_sessions.disconnected_at,EXCLUDED.disconnected_at)
 WHERE network_sessions.mode='proxy' AND network_sessions.protocol=EXCLUDED.protocol AND (network_sessions.state='online' OR ($7 AND network_sessions.state='disconnected'))
 AND network_sessions.proxy_credential_id=EXCLUDED.proxy_credential_id
 AND network_sessions.user_id=EXCLUDED.user_id AND network_sessions.subscription_id=EXCLUDED.subscription_id
 AND network_sessions.client_ip=EXCLUDED.client_ip AND network_sessions.connected_at=EXCLUDED.connected_at
 AND network_sessions.upload_bytes<=EXCLUDED.upload_bytes AND network_sessions.download_bytes<=EXCLUDED.download_bytes
 RETURNING agent_session_id), revoked AS (
 DELETE FROM proxy_tunnel_tickets t USING reported
 WHERE $7 AND t.node_id=$1 AND t.tunnel_id::text=reported.agent_session_id
 )
 SELECT count(*) FROM reported`, node, v.SessionID.String(), ip.Unmap().String(), v.ConnectedAt, v.UploadBytes, v.DownloadBytes, v.Closed, v.ReservationID, v.Protocol, v.LastActivityAt).Scan(&reported)
	if err != nil {
		return err
	}
	if reported != 1 {
		return errReportRejected
	}
	return nil
}

// RegisterNode reserves a dedicated proxy-prefixed identity, without advertising DNS routing capacity.
func (s Store) RegisterNode(ctx context.Context, node, region string, capacity int, ports ...int) error {
	return s.registerNode(ctx, node, region, capacity, false, ports...)
}

func (s Store) registerNode(ctx context.Context, node, region string, capacity int, udp bool, ports ...int) error {
	var httpPort, socksPort int
	if len(ports) > 0 {
		httpPort = ports[0]
	}
	if len(ports) > 1 {
		socksPort = ports[1]
	}
	if (udp && socksPort == 0) || len(node) < 7 || len(node) > 128 || node[:6] != "proxy-" || len(region) == 0 || len(region) > 64 || capacity < 1 || capacity > 1000000 || httpPort < 0 || httpPort > 65535 || socksPort < 0 || socksPort > 65535 || (socksPort != 0 && socksPort == httpPort) {
		return errors.New("invalid proxy node")
	}
	tag, err := s.DB.Exec(ctx, `INSERT INTO network_agent_health(id,region,sni_capacity,route_capacity,status,last_seen_at,proxy_capacity,proxy_http_port,proxy_socks5_port,proxy_socks5_udp,proxy_disabled,validation)
 VALUES($1,$2,0,0,'online',now(),$3,$4,$5,$6,true,'pending')
 ON CONFLICT(id) DO UPDATE SET last_seen_at=now(),status='online',proxy_capacity=EXCLUDED.proxy_capacity,proxy_http_port=EXCLUDED.proxy_http_port,proxy_socks5_port=EXCLUDED.proxy_socks5_port,proxy_socks5_udp=EXCLUDED.proxy_socks5_udp
 WHERE network_agent_health.region=EXCLUDED.region AND network_agent_health.sni_capacity=0 AND network_agent_health.route_capacity=0`, node, region, capacity, httpPort, socksPort, udp)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("node identity conflict")
	}
	return nil
}
