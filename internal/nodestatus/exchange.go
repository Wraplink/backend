// Package nodestatus exchanges lifecycle revisions on authenticated control polls.
package nodestatus

import (
	"github.com/jackc/pgx/v5/pgxpool"
	"net/http"
	"strconv"
)

// Exchange acknowledges only the version applied by this node. An old poll
// cannot acknowledge a later transition, including disable-enable-disable.
func Exchange(r *http.Request, db *pgxpool.Pool, kind, id string) (bool, int64, error) {
	ctx := r.Context()
	if ack, err := strconv.ParseInt(r.Header.Get("X-Node-Applied"), 10, 64); err == nil && ack > 0 {
		if _, err = db.Exec(ctx, `UPDATE network_node_events SET applied_at=clock_timestamp()
 WHERE kind=$1 AND node_id=$2 AND seq=$3 AND applied_at IS NULL`, kind, id, ack); err != nil {
			return false, 0, err
		}
	}
	var disabled bool
	var seq int64
	query := "SELECT proxy_disabled,"
	if kind == "dns" {
		query = "SELECT disabled,"
	}
	query += `coalesce((SELECT seq FROM network_node_events WHERE kind=$1 AND node_id=$2 ORDER BY seq DESC LIMIT 1),0) FROM `
	if kind == "dns" {
		query += "network_dns_admin"
	} else {
		query += "network_agent_health"
	}
	err := db.QueryRow(ctx, query+" WHERE id=$2", kind, id).Scan(&disabled, &seq)
	return disabled, seq, err
}
