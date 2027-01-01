package proxycredentials

import (
	"context"
	"crypto/sha256"
	"errors"
	"log/slog"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const MaxReservationBytes int64 = 4 * 1024 * 1024

type Reservation struct {
	ID             uuid.UUID
	SubscriptionID uuid.UUID
	Unlimited      bool
	Bytes          int64
	ExpiresAt      time.Time
}

// Reserve tracks outstanding limited-plan allowances separately from actual usage.
func (s Store) Reserve(ctx context.Context, node string, credential uuid.UUID, requested int64, requestID uuid.UUID) (Reservation, error) {
	return s.reserve(ctx, node, credential, requested, requestID, false, uuid.Nil, uuid.Nil, "")
}

func (s Store) reserve(ctx context.Context, node string, credential uuid.UUID, requested int64, requestID uuid.UUID, requireActivation bool, tunnel, subscription uuid.UUID, ticket string) (Reservation, error) {
	var out Reservation
	if node == "" || credential == uuid.Nil || requested <= 0 || requested > MaxReservationBytes {
		return out, errors.New("invalid reservation")
	}
	if requestID == uuid.Nil {
		var err error
		requestID, err = uuid.NewRandom()
		if err != nil {
			return out, err
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	if tunnel != uuid.Nil {
		hash := sha256.Sum256([]byte(ticket))
		var current uuid.UUID
		err = tx.QueryRow(ctx, `SELECT tunnel_id FROM proxy_tunnel_tickets
			WHERE tunnel_id=$1 AND node_id=$2 AND secret_hash=$3 AND expires_at>clock_timestamp()
			FOR SHARE`, tunnel, node, hash[:]).Scan(&current)
		if err != nil {
			return out, err
		}
	}
	// Serialize retries even if the user's subscription changes between attempts.
	if _, err = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", requestID.String()); err != nil {
		return out, err
	}
	existing := Reservation{ID: requestID}
	var previousNode string
	var previousCredential, previousTunnel uuid.UUID
	var previousRequested int64
	var usable bool
	err = tx.QueryRow(ctx, `SELECT node_id,credential_id,requested_bytes,COALESCE(tunnel_id,'00000000-0000-0000-0000-000000000000'::uuid),subscription_id,reserved_bytes,unlimited,expires_at,
 settled_at IS NULL AND expires_at>now() FROM proxy_usage_reservations WHERE id=$1`, requestID).
		Scan(&previousNode, &previousCredential, &previousRequested, &previousTunnel, &existing.SubscriptionID, &existing.Bytes, &existing.Unlimited, &existing.ExpiresAt, &usable)
	if err == nil {
		if previousNode != node || previousCredential != credential || previousRequested != requested || previousTunnel != tunnel || (subscription != uuid.Nil && existing.SubscriptionID != subscription) || !usable {
			return out, errors.New("reservation unavailable")
		}
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	var remaining int64
	var unlimited bool
	err = tx.QueryRow(ctx, `SELECT sub.id,sub.unlimited_bandwidth,GREATEST(sub.data_limit_bytes-sub.used_bytes,0),LEAST(sub.expires_at,now()+interval '60 seconds')
 FROM proxy_credentials c JOIN users u ON u.id=c.user_id JOIN user_subscriptions sub ON sub.user_id=u.id
 WHERE c.id=$1 AND c.revoked_at IS NULL AND u.account_status='active'
 AND ($2='00000000-0000-0000-0000-000000000000'::uuid OR sub.id=$2)
 AND (c.proxy_node_id=$3 AND EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a
   WHERE a.id=c.id AND a.subscription_id=sub.id))
 AND sub.status='active'  AND sub.starts_at<=now() AND sub.expires_at>now()
 AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
 ORDER BY sub.starts_at DESC LIMIT 1 FOR UPDATE OF sub`, credential, subscription, node).Scan(&out.SubscriptionID, &unlimited, &remaining, &out.ExpiresAt)
	if err != nil {
		return Reservation{}, err
	}
	out.Unlimited = unlimited
	out.Bytes, err = remainingAllowance(ctx, tx, out.SubscriptionID, unlimited, requested, remaining)
	if err != nil {
		return Reservation{}, err
	}
	out.ID = requestID
	if _, err = tx.Exec(ctx, `INSERT INTO proxy_usage_reservations(id,node_id,credential_id,subscription_id,reserved_bytes,expires_at,unlimited,requested_bytes,activated,tunnel_id) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,NULLIF($10,'00000000-0000-0000-0000-000000000000'::uuid))`, out.ID, node, credential, out.SubscriptionID, out.Bytes, out.ExpiresAt, out.Unlimited, requested, !requireActivation, tunnel); err != nil {
		return Reservation{}, err
	}
	if err = tx.Commit(ctx); err != nil {
		return Reservation{}, err
	}
	return out, nil
}

// The caller holds the subscription row lock for every forwarding mode.
func remainingAllowance(ctx context.Context, tx pgx.Tx, subscription uuid.UUID, unlimited bool, requested, remaining int64) (int64, error) {
	if unlimited {
		return requested, nil
	}
	var held int64
	err := tx.QueryRow(ctx, `SELECT COALESCE(SUM(reserved_bytes),0)::bigint FROM proxy_usage_reservations
		WHERE subscription_id=$1 AND settled_at IS NULL AND NOT unlimited AND (activated OR expires_at>statement_timestamp())`,
		subscription).Scan(&held)
	if err != nil {
		return 0, err
	}
	available := min(requested, remaining-held)
	if available <= 0 {
		return 0, errors.New("quota exhausted")
	}
	return available, nil
}

// Activate is idempotent while the reservation is usable. The edge must have
// a successful activation response before forwarding any bytes.
func (s Store) Activate(ctx context.Context, node string, id uuid.UUID) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sub uuid.UUID
	err = tx.QueryRow(ctx, `SELECT sub.id FROM proxy_usage_reservations r
		JOIN user_subscriptions sub ON sub.id=r.subscription_id WHERE r.id=$1 AND r.node_id=$2
		FOR UPDATE OF sub`, id, node).Scan(&sub)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE proxy_usage_reservations SET activated=true
		WHERE id=$1 AND node_id=$2 AND settled_at IS NULL AND expires_at>clock_timestamp()
		AND NOT EXISTS(SELECT FROM network_agent_health h WHERE $2 IN ('sni:'||h.id,'route:'||h.id) AND (h.proxy_disabled OR NOT network_node_synced('edge',h.id)))
 AND (edge_entitlement_id IS NULL OR EXISTS (
			SELECT 1 FROM network_entitlements e JOIN user_subscriptions sub ON sub.id=e.subscription_id
			JOIN users u ON u.id=sub.user_id WHERE e.id=proxy_usage_reservations.edge_entitlement_id
			AND e.status='active' AND network_live(e.last_activity_at) AND sub.status='active' AND sub.expires_at>clock_timestamp() AND u.account_status='active'))
		AND (route_allocation_id IS NULL OR EXISTS (
			SELECT 1 FROM network_allocations a
			WHERE a.id=proxy_usage_reservations.route_allocation_id
			AND a.generation=proxy_usage_reservations.route_allocation_generation
			AND 'route:' || a.agent_id=$2 AND a.type='route' AND a.state='active'
			AND a.expires_at>=proxy_usage_reservations.expires_at
			AND a.expires_at>clock_timestamp() FOR SHARE))
		AND (tunnel_id IS NULL OR EXISTS (SELECT 1 FROM proxy_tunnel_tickets t
			JOIN proxy_credentials c ON c.id=t.credential_id
			JOIN user_subscriptions sub ON sub.id=t.subscription_id
			JOIN users u ON u.id=c.user_id
			WHERE c.revoked_at IS NULL AND u.account_status='active'
			AND sub.status='active' AND sub.expires_at>clock_timestamp()
			AND (sub.unlimited_bandwidth OR sub.used_bytes<sub.data_limit_bytes)
			AND (c.proxy_node_id=$2 AND EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a
				WHERE a.id=c.id AND a.subscription_id=sub.id))
			AND NOT EXISTS (SELECT 1 FROM network_agent_health n WHERE n.id=t.node_id AND n.proxy_disabled)
			AND t.tunnel_id=proxy_usage_reservations.tunnel_id AND t.node_id=$2 AND t.expires_at>clock_timestamp()))`, id, node)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("reservation unavailable")
	}
	return tx.Commit(ctx)
}

// Settle is final and idempotent for identical counters. It remains available
// after credential revocation so completed usage can be reconciled.
func (s Store) Settle(ctx context.Context, node string, id uuid.UUID, upload, download int64) error {
	return s.settle(ctx, node, id, upload, download, uuid.Nil, "")
}

func (s Store) settle(ctx context.Context, node string, id uuid.UUID, upload, download int64, actor uuid.UUID, evidence string) error {
	if node == "" || id == uuid.Nil || upload < 0 || download < 0 {
		return errors.New("invalid settlement")
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var sub uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT sub.id FROM proxy_usage_reservations r
		JOIN user_subscriptions sub ON sub.id=r.subscription_id WHERE r.id=$1 AND r.node_id=$2
		FOR UPDATE OF sub`, id, node).Scan(&sub); err != nil {
		return err
	}
	var reserved, oldUp, oldDown int64
	var settled, activated, unlimitedRoute, expired bool
	err = tx.QueryRow(ctx, `SELECT subscription_id,reserved_bytes,upload_bytes,download_bytes,settled_at IS NOT NULL,activated,(unlimited AND route_allocation_id IS NOT NULL),expires_at<=clock_timestamp() FROM proxy_usage_reservations WHERE id=$1 AND node_id=$2 FOR UPDATE`, id, node).Scan(&sub, &reserved, &oldUp, &oldDown, &settled, &activated, &unlimitedRoute, &expired)
	if err != nil {
		return err
	}
	if upload > math.MaxInt64-download || (!unlimitedRoute && (upload > reserved || download > reserved-upload)) || (!activated && (upload != 0 || download != 0)) {
		return errors.New("allowance exceeded")
	}
	if settled {
		if oldUp == upload && oldDown == download {
			slog.DebugContext(ctx, "duplicate bandwidth settlement", "node", node)
			return nil
		}
		return errors.New("conflicting settlement")
	}
	if actor != uuid.Nil && (!expired || !activated) {
		return errors.New("reservation is not eligible for reconciliation")
	}
	if total := upload + download; total > 0 {
		source := "proxy"
		if strings.HasPrefix(node, "sni:") {
			source = "edge-sni"
		} else if strings.HasPrefix(node, "route:") {
			source = "edge-route"
		}
		var user uuid.UUID
		err = tx.QueryRow(ctx, `UPDATE user_subscriptions
			SET used_bytes=used_bytes+$2, updated_at=now()
			WHERE id=$1 AND used_bytes <= 9223372036854775807 - $2
			RETURNING user_id`, sub, total).Scan(&user)
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO traffic_usage_reports
			(report_id, subscription_id, user_id, source, upload_bytes, download_bytes, reported_at)
			VALUES ($1,$2,$3,$6,$4,$5,now())`, source+":"+id.String(), sub, user, upload, download, source); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(ctx, "UPDATE proxy_usage_reservations SET upload_bytes=$2,download_bytes=$3,settled_at=now(),reconciled_by=NULLIF($4,'00000000-0000-0000-0000-000000000000'::uuid),reconciliation_evidence=NULLIF($5,'') WHERE id=$1", id, upload, download, actor, evidence); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
