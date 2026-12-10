package proxycredentials

import (
	"net/http"

	"backend/internal/requestcontext"
)

type NodeEndpoint struct {
	ID        string `json:"id"`
	Host      string `json:"host"`
	SOCKSPort int    `json:"socksPort" yaml:"socks-port"`
	HTTPSPort int    `json:"httpsPort" yaml:"https-port"`
}

type nodeStatus struct {
	NodeEndpoint
	Region string `json:"region"`
	Online bool   `json:"online"`
}

func (h *Handler) Nodes(w http.ResponseWriter, r *http.Request) {
	if _, ok := requestcontext.UserID(r.Context()); !ok {
		respond(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	nodes := make([]nodeStatus, 0, len(h.Endpoints))
	ids := make([]string, 0, len(h.Endpoints))
	for _, endpoint := range h.Endpoints {
		nodes = append(nodes, nodeStatus{NodeEndpoint: endpoint})
		ids = append(ids, endpoint.ID)
	}
	rows, err := h.Store.DB.Query(r.Context(), `SELECT id,region,status='online' AND last_seen_at >= now()-interval '45 seconds'
		FROM network_agent_health WHERE id=ANY($1)`, ids)
	if err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "nodes unavailable"})
		return
	}
	defer rows.Close()
	update := func() error {
		for rows.Next() {
			var id, region string
			var online bool
			if err := rows.Scan(&id, &region, &online); err != nil {
				return err
			}
			for i := range nodes {
				if nodes[i].ID == id {
					nodes[i].Region = region
					nodes[i].Online = online
					break
				}
			}
		}
		return rows.Err()
	}
	if err := update(); err != nil {
		respond(w, http.StatusServiceUnavailable, map[string]string{"error": "nodes unavailable"})
		return
	}
	respond(w, http.StatusOK, nodes)
}
