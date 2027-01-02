package proxycredentials

import (
	"context"
	"net/http"
	"slices"
	"time"

	"backend/internal/requestcontext"
)

type NodeEndpoint struct {
	ID         string `json:"id"`
	Host       string `json:"host"`
	SOCKSPort  int    `json:"socksPort" yaml:"socks-port"`
	HTTPSPort  int    `json:"httpsPort" yaml:"https-port"`
	HTTPPort   int    `json:"httpPort" yaml:"http-port"`
	PublicIPv4 string `json:"publicIpv4"`
}

type nodeStatus struct {
	NodeEndpoint
	Region           string `json:"region"`
	Online           bool   `json:"online"`
	Disabled         bool   `json:"disabled"`
	Capacity         int    `json:"capacity"`
	Sessions         int    `json:"sessions"`
	UploadBytes      int64  `json:"uploadBytes"`
	DownBytes        int64  `json:"downloadBytes"`
	HTTPReportedPort int    `json:"httpReportedPort"`
	HTTPReady        bool   `json:"httpReady"`
	SOCKS5Port       int    `json:"socks5Port"`
	SOCKS5UDPReady   bool   `json:"socks5UdpReady"`
	SOCKS5Ready      bool   `json:"socks5Ready"`
}

func (h *Handler) Nodes(w http.ResponseWriter, r *http.Request) {
	if _, ok := requestcontext.UserID(r.Context()); !ok {
		respond(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	h.listNodes(w, r, false)
}

func (h *Handler) AdminNodes(w http.ResponseWriter, r *http.Request) {
	h.listNodes(w, r, true)
}

func (h *Handler) listNodes(w http.ResponseWriter, r *http.Request, admin bool) {
	nodes := make([]nodeStatus, 0)
	for _, endpoint := range h.Endpoints {
		nodes = append(nodes, nodeStatus{NodeEndpoint: endpoint})
	}
	err := h.applyNodeHealth(r.Context(), &nodes, admin)
	if err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "nodes unavailable"})
		return
	}
	if !admin {
		nodes = slices.DeleteFunc(nodes, func(n nodeStatus) bool { return n.Disabled || n.Host == "" })
	}
	respond(w, http.StatusOK, nodes)
}

func (h *Handler) applyNodeHealth(ctx context.Context, nodes *[]nodeStatus, admin bool) error {
	ttl := 45 * time.Second
	if admin && h.OfflineAfter > 0 {
		ttl = h.OfflineAfter
	}
	rows, err := h.Store.DB.Query(ctx, `SELECT n.id,n.region,n.status='online' AND n.last_seen_at > now()-($1::double precision * interval '1 second'),
		n.proxy_disabled,n.proxy_capacity,n.proxy_http_port,n.proxy_socks5_port,n.proxy_socks5_udp,e.host,host(e.public_ipv4),e.http_port,e.https_port,e.socks_port
		FROM network_agent_health n LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
		WHERE n.proxy_capacity IS NOT NULL AND n.proxy_capacity>0 ORDER BY n.id`, ttl.Seconds())
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var n nodeStatus
		var host, ipv4 *string
		var httpPort, httpsPort, socksPort *int
		if err := rows.Scan(&n.ID, &n.Region, &n.Online, &n.Disabled, &n.Capacity, &n.HTTPReportedPort, &n.SOCKS5Port, &n.SOCKS5UDPReady, &host, &ipv4, &httpPort, &httpsPort, &socksPort); err != nil {
			return err
		}
		index := slices.IndexFunc(*nodes, func(existing nodeStatus) bool { return existing.ID == n.ID })
		if index >= 0 {
			n.NodeEndpoint = (*nodes)[index].NodeEndpoint
		}
		if host != nil {
			n.Host, n.HTTPPort, n.HTTPSPort, n.SOCKSPort = *host, *httpPort, *httpsPort, *socksPort
			n.PublicIPv4 = ""
			if ipv4 != nil {
				n.PublicIPv4 = *ipv4
			}
		}
		if n.HTTPPort == 0 && host == nil {
			n.HTTPPort = n.HTTPReportedPort
		}
		ready := n.Online && !n.Disabled
		n.HTTPReady = n.PublicIPv4 != "" && ready && n.HTTPReportedPort > 0 && n.HTTPPort == n.HTTPReportedPort
		n.SOCKS5Ready = n.PublicIPv4 != "" && ready && n.SOCKS5Port > 0 && n.SOCKS5Port != n.HTTPSPort && n.SOCKS5Port != n.SOCKSPort && n.SOCKS5Port != n.HTTPPort
		n.SOCKS5UDPReady = n.SOCKS5UDPReady && n.SOCKS5Ready
		if !admin && !n.SOCKS5Ready {
			n.SOCKS5Port = 0
		}
		if index >= 0 {
			(*nodes)[index] = n
		} else if admin || host != nil {
			*nodes = append(*nodes, n)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	if !admin {
		return nil
	}
	// Session reports describe presence and can be stale or missing after a
	// restart. Use the same settled counters that charge the subscription.
	usage, err := h.Store.DB.Query(ctx, `WITH active AS (
		SELECT agent_id, count(*) AS sessions FROM network_sessions
		WHERE mode='proxy' AND state='online' AND last_report_at>=now()-interval '45 seconds'
		GROUP BY agent_id
	), settled AS (
		SELECT r.node_id, sum(r.upload_bytes)::bigint AS uploaded, sum(r.download_bytes)::bigint AS downloaded
		FROM proxy_usage_reservations r
		WHERE r.settled_at IS NOT NULL AND r.node_id NOT LIKE 'sni:%' AND r.node_id NOT LIKE 'route:%'
		GROUP BY r.node_id
	)
	SELECT coalesce(a.agent_id, s.node_id), coalesce(a.sessions, 0), coalesce(s.uploaded, 0), coalesce(s.downloaded, 0)
	FROM active a FULL OUTER JOIN settled s ON a.agent_id=s.node_id`)
	if err != nil {
		return err
	}
	defer usage.Close()
	for usage.Next() {
		var id string
		var sessions int
		var up, down int64
		if err := usage.Scan(&id, &sessions, &up, &down); err != nil {
			return err
		}
		if i := slices.IndexFunc(*nodes, func(n nodeStatus) bool { return n.ID == id }); i >= 0 {
			(*nodes)[i].Sessions, (*nodes)[i].UploadBytes, (*nodes)[i].DownBytes = sessions, up, down
		}
	}
	return usage.Err()
}
