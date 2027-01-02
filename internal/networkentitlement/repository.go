package networkentitlement

import (
	"backend/internal/emailnotifications"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Repository struct {
	db *pgxpool.Pool
}

type subscriptionState struct {
	ID                 uuid.UUID
	PlanCode           string
	DataLimitBytes     int64
	UnlimitedBandwidth bool
	UsedBytes          int64
	StartsAt           time.Time
	ExpiresAt          time.Time
}

func NewRepository(db *pgxpool.Pool) *Repository {
	if db == nil {
		panic("networkentitlement: nil database")
	}

	return &Repository{db: db}
}

// Activate retries transactions aborted by PostgreSQL concurrency control.
// Every attempt uses a fresh serializable transaction and reacquires IP locks.
type ProxySelection struct {
	Node, Protocol string
}

func (r *Repository) Activate(
	ctx context.Context,
	userID uuid.UUID,
	clientIP net.IP,
	approvalID uuid.UUID,
	selected ...ProxySelection,
) (*Entitlement, error) {
	const maxAttempts = 3
	var result *Entitlement
	var err error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		result, err = r.activateOnce(ctx, userID, clientIP, approvalID, selected...)
		if err == nil && result.ProxyNode != "" {
			return r.awaitBinding(ctx, result)
		}
		if err == nil || !isRetryableTransactionError(err) || attempt == maxAttempts-1 {
			return result, err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
	return result, err
}

func isRetryableTransactionError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

func (r *Repository) activateOnce(
	ctx context.Context,
	userID uuid.UUID,
	clientIP net.IP,
	approvalID uuid.UUID,
	selected ...ProxySelection,
) (*Entitlement, error) {
	if clientIP.To16() == nil {
		return nil, ErrInvalidClientIP
	}

	tx, err := r.db.BeginTx(
		ctx,
		pgx.TxOptions{IsoLevel: pgx.Serializable},
	)
	if err != nil {
		return nil, fmt.Errorf("begin entitlement transaction: %w", err)
	}
	defer func() {
		_ = tx.Rollback(ctx)
	}()

	// Lock both the requested IP and any existing IP before taking
	// subscription row locks. Sorting avoids reversed-lock deadlocks.
	var previousIP string
	err = tx.QueryRow(ctx, `SELECT host(client_ip) FROM network_entitlements
		WHERE user_id = $1 AND status = 'active' LIMIT 1`, userID).Scan(&previousIP)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("lookup prior IP: %w", err)
	}
	ips := []string{clientIP.String()}
	if previousIP != "" && previousIP != ips[0] {
		ips = append(ips, previousIP)
	}
	sort.Strings(ips)
	for _, ip := range ips {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", ip); err != nil {
			return nil, fmt.Errorf("lock entitlement IP: %w", err)
		}
	}

	// Serialize activation with account deletion so a request that passed
	// authentication just before deletion cannot create a new entitlement.
	var accountStatus string
	if err := tx.QueryRow(ctx, "SELECT account_status FROM users WHERE id = $1 FOR UPDATE", userID).Scan(&accountStatus); err != nil {
		return nil, fmt.Errorf("check account status before activation: %w", err)
	}
	if accountStatus != "active" {
		return nil, ErrEntitlementNotFound
	}

	var mode ConnectionMode
	if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT mode FROM user_connection_modes WHERE user_id=$1),'gaming')`, userID).Scan(&mode); err != nil {
		return nil, err
	}
	var selection ProxySelection
	if len(selected) > 0 {
		selection = selected[0]
	}
	if approvalID != uuid.Nil {
		if err := consumeIPApproval(ctx, tx, userID, approvalID, clientIP.String(), &selection); err != nil {
			return nil, err
		}
	}
	var node string
	if mode == ConnectionModeProxy {
		if selection.Node == "" {
			return nil, ErrProxyUnavailable
		}
		// TLS is mandatory on registered proxies. Optional plaintext ports must match live advertisements.
		err := tx.QueryRow(ctx, `SELECT n.id FROM ready_proxy_ip_nodes n JOIN network_agent_health h ON h.id=n.id
 LEFT JOIN proxy_node_endpoints e ON e.node_id=n.id
 WHERE n.id=$1 AND NOT h.proxy_disabled AND network_node_synced('proxy',h.id)
 AND (h.proxy_capacity>(SELECT count(*) FROM proxy_credentials c WHERE c.proxy_node_id=h.id AND c.revoked_at IS NULL AND c.user_id<>$3)
 OR EXISTS(SELECT FROM proxy_credentials c WHERE c.user_id=$3 AND c.proxy_node_id=h.id AND c.revoked_at IS NULL))
 AND CASE $2::text
 WHEN 'http' THEN h.proxy_http_port>0 AND (e.node_id IS NULL OR e.http_port=h.proxy_http_port)
 WHEN 'plain' THEN h.proxy_socks5_port>0 AND (e.node_id IS NULL OR (e.public_ipv4 IS NOT NULL AND h.proxy_socks5_port NOT IN(e.https_port,e.socks_port,e.http_port)))
 WHEN 'tls' THEN true WHEN 'https' THEN true ELSE false END FOR UPDATE OF h`, selection.Node, selection.Protocol,userID).Scan(&node)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrProxyUnavailable
		}
		if err != nil {
			return nil, err
		}
	}

	// Promote a reserved plan when the current plan has expired or exhausted its quota.
	if _, err := tx.Exec(ctx, "SELECT promote_user_subscription($1)", userID); err != nil {
		return nil, fmt.Errorf("reconcile subscription before connection: %w", err)
	}

	subscription, err := lockUsableSubscription(
		ctx,
		tx,
		userID,
	)
	if err != nil {
		return nil, err
	}

	// Idle expiration must run separately; revoking unrelated IPs here breaks lock ordering.

	existing, err := currentEntitlementForUpdate(
		ctx,
		tx,
		userID,
	)
	if err != nil {
		return nil, err
	}

	clientIPText := clientIP.String()
	if _, err := tx.Exec(ctx, `INSERT INTO network_saved_ips (user_id, client_ip, last_used_at)
		VALUES ($1, $2::inet, now()) ON CONFLICT (user_id, client_ip)
		DO UPDATE SET last_used_at = EXCLUDED.last_used_at`, userID, clientIPText); err != nil {
		return nil, fmt.Errorf("save connection IP: %w", err)
	}
	if existing != nil &&
		existing.SubscriptionID == subscription.ID &&
		existing.ClientIP == clientIPText {
		existing.Status = "active"
		existing.PlanCode = subscription.PlanCode
		existing.DataLimitBytes = subscription.DataLimitBytes
		existing.UnlimitedBandwidth = subscription.UnlimitedBandwidth
		existing.UsedBytes = subscription.UsedBytes
		existing.RemainingBytes = remainingBytes(
			subscription.DataLimitBytes,
			subscription.UsedBytes,
		)
		existing.StartsAt = subscription.StartsAt
		existing.ExpiresAt = subscription.ExpiresAt

		existing.ProxyNode, existing.ProxyProtocol = node, selection.Protocol
		existing.ConnectionMode = mode
		if err := bindProxyIP(ctx, tx, mode, node, selection.Protocol, userID, existing.ID); err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, fmt.Errorf("commit existing entitlement: %w", err)
		}
		return existing, nil
	}

	if err := ensureClientIPAvailable(
		ctx,
		tx,
		userID,
		clientIPText,
	); err != nil {
		return nil, err
	}

	if _, err := tx.Exec(
		ctx,
		`UPDATE network_entitlements
		 SET status = 'revoked',
		     revoked_at = now(),
		     updated_at = now()
		 WHERE user_id = $1
		   AND status = 'active'`,
		userID,
	); err != nil {
		return nil, fmt.Errorf("revoke previous entitlement: %w", err)
	}

	var result Entitlement
	err = tx.QueryRow(
		ctx,
		`INSERT INTO network_entitlements (
			user_id,
			subscription_id,
			client_ip,
			status
		 ) VALUES ($1, $2, $3::inet, 'active')
		 RETURNING
			id,
			subscription_id,
			host(client_ip),
			status,
			activated_at`,
		userID,
		subscription.ID,
		clientIPText,
	).Scan(
		&result.ID,
		&result.SubscriptionID,
		&result.ClientIP,
		&result.Status,
		&result.ActivatedAt,
	)
	if err != nil {
		if isClientIPConflict(err) {
			return nil, ErrClientIPInUse
		}
		return nil, fmt.Errorf("insert network entitlement: %w", err)
	}

	result.PlanCode = subscription.PlanCode
	result.DataLimitBytes = subscription.DataLimitBytes
	result.UnlimitedBandwidth = subscription.UnlimitedBandwidth
	result.UsedBytes = subscription.UsedBytes
	result.RemainingBytes = remainingBytes(
		subscription.DataLimitBytes,
		subscription.UsedBytes,
	)
	result.StartsAt = subscription.StartsAt
	result.ExpiresAt = subscription.ExpiresAt

	result.ProxyNode, result.ProxyProtocol = node, selection.Protocol
	result.ConnectionMode = mode
	if err := bindProxyIP(ctx, tx, mode, node, selection.Protocol, userID, result.ID); err != nil {
		return nil, err
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit network entitlement: %w", err)
	}

	if existing != nil && existing.ClientIP != clientIPText && os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED") == "true" {
		if err := func() error {
			nt, err := r.db.Begin(ctx)
			if err != nil {
				return err
			}
			defer nt.Rollback(ctx)
			if _, err = emailnotifications.EnqueueTx(ctx, nt, userID, "NETWORK_IP_CHANGED", result.ID.String(), map[string]any{}); err != nil {
				return err
			}
			return nt.Commit(ctx)
		}(); err != nil {
			slog.Warn("could not queue network IP change notification", "error", err)
		}
	}
	return &result, nil
}

func (r *Repository) Current(
	ctx context.Context,
	userID uuid.UUID,
) (*Entitlement, error) {
	if _, err := r.db.Exec(ctx, "SELECT promote_user_subscription($1)", userID); err != nil {
		return nil, fmt.Errorf("reconcile network subscription: %w", err)
	}
	const query = `
		SELECT
			e.id,
			e.subscription_id,
			host(e.client_ip),
			CASE
				WHEN s.status = 'active'
				 AND EXISTS (SELECT FROM users u WHERE u.id=e.user_id AND u.account_status='active')
				 AND s.starts_at <= now()
				 AND s.expires_at > now()
				 AND (s.unlimited_bandwidth OR s.used_bytes < s.data_limit_bytes)
                 AND network_live(e.last_activity_at)
                 AND (COALESCE(m.mode,'gaming') <> 'proxy' OR (
                    EXISTS (SELECT 1 FROM active_proxy_ip_authorizations a JOIN proxy_credentials c ON c.id=a.id JOIN ready_proxy_ip_nodes n ON n.id=c.proxy_node_id WHERE a.entitlement_id=e.id)
                 ))
				THEN 'active'
				ELSE 'inactive'
			END,
			s.plan_code,
			COALESCE(m.mode, 'gaming'),
			s.data_limit_bytes,
            s.unlimited_bandwidth,
			s.used_bytes,
			CASE WHEN s.unlimited_bandwidth THEN 0 ELSE GREATEST(s.data_limit_bytes - s.used_bytes, 0) END,
			s.starts_at,
			s.expires_at,
			e.activated_at,COALESCE((SELECT proxy_protocol FROM proxy_credentials c WHERE c.entitlement_id=e.id AND c.revoked_at IS NULL),''),COALESCE((SELECT proxy_node_id FROM proxy_credentials c WHERE c.entitlement_id=e.id AND c.revoked_at IS NULL),'')
 FROM network_entitlements e
		JOIN user_subscriptions s ON s.id = e.subscription_id
		LEFT JOIN user_connection_modes m ON m.user_id = e.user_id
		WHERE e.user_id = $1
		  AND e.status = 'active'
		ORDER BY e.activated_at DESC
		LIMIT 1
	`

	var result Entitlement
	err := r.db.QueryRow(ctx, query, userID).Scan(
		&result.ID,
		&result.SubscriptionID,
		&result.ClientIP,
		&result.Status,
		&result.PlanCode,
		&result.ConnectionMode,
		&result.DataLimitBytes,
		&result.UnlimitedBandwidth,
		&result.UsedBytes,
		&result.RemainingBytes,
		&result.StartsAt,
		&result.ExpiresAt,
		&result.ActivatedAt, &result.ProxyProtocol, &result.ProxyNode,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrEntitlementNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get current network entitlement: %w", err)
	}

	return &result, nil
}

// Deactivate also retries serializable conflicts with concurrent IP activation.
func (r *Repository) Deactivate(ctx context.Context, userID uuid.UUID) error {
	const maxAttempts = 3
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := r.deactivateOnce(ctx, userID)
		if err == nil || !isRetryableTransactionError(err) || attempt == maxAttempts-1 {
			return err
		}
		timer := time.NewTimer(time.Duration(attempt+1) * 20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

func (r *Repository) deactivateOnce(ctx context.Context, userID uuid.UUID) error {
	tx, err := r.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return fmt.Errorf("begin entitlement deactivation: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Lock each active IP before revocation so usage attribution cannot
	// race the transition to a different owner.
	rows, err := tx.Query(ctx, `SELECT host(client_ip) FROM network_entitlements
		WHERE user_id = $1 AND status = 'active' ORDER BY client_ip`, userID)
	if err != nil {
		return fmt.Errorf("find entitlement IPs: %w", err)
	}
	var ips []string
	for rows.Next() {
		var ip string
		if err := rows.Scan(&ip); err != nil {
			rows.Close()
			return err
		}
		ips = append(ips, ip)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", ip); err != nil {
			return fmt.Errorf("lock deactivated IP: %w", err)
		}
	}
	result, err := tx.Exec(ctx, `UPDATE network_entitlements
		SET disconnect_reason='USER_DISCONNECTED', status = 'revoked', revoked_at = now(), updated_at = now()
		WHERE user_id = $1 AND status = 'active'`, userID)
	if err != nil {
		return fmt.Errorf("deactivate network entitlement: %w", err)
	}
	if result.RowsAffected() == 0 {
		return ErrEntitlementNotFound
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit entitlement deactivation: %w", err)
	}
	return nil
}

// bindProxyIP creates an internal identity for the existing tunnel and quota ledger.
// Credential login excludes these identities.
func bindProxyIP(ctx context.Context, tx pgx.Tx, mode ConnectionMode, node, protocol string, user, entitlement uuid.UUID) error {
	if mode != ConnectionModeProxy {
		return nil
	}
	if _, err := tx.Exec(ctx, "DELETE FROM network_proxy_recovery WHERE entitlement_id=$1", entitlement); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE proxy_credentials SET revoked_at=now() WHERE entitlement_id=$1 AND revoked_at IS NULL AND (proxy_node_id IS DISTINCT FROM $2 OR proxy_protocol IS DISTINCT FROM $3 OR (applied_at IS NULL AND created_at<=now()-interval '6 seconds'))`, entitlement, node, protocol); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `INSERT INTO proxy_credentials(id,user_id,secret_hash,entitlement_id,proxy_node_id,proxy_protocol)
		VALUES($1,$2,decode(repeat('00',32),'hex'),$3,$4,$5)
		ON CONFLICT (entitlement_id) WHERE entitlement_id IS NOT NULL AND revoked_at IS NULL DO NOTHING`, uuid.New(), user, entitlement, node, protocol)
	return err
}

// GetMode returns the saved user preference, defaulting to gaming for new users.
func (r *Repository) GetMode(ctx context.Context, userID uuid.UUID) (ConnectionMode, error) {
	var mode ConnectionMode
	err := r.db.QueryRow(ctx,
		`SELECT COALESCE((SELECT mode FROM user_connection_modes WHERE user_id = $1), 'gaming')`,
		userID,
	).Scan(&mode)
	if err != nil {
		return "", fmt.Errorf("get connection mode: %w", err)
	}
	return mode, nil
}

// SetMode persists a user-scoped preference, regardless of connection state.
func (r *Repository) SetMode(ctx context.Context, userID uuid.UUID, mode ConnectionMode) error {
	if !mode.Valid() {
		return ErrInvalidConnectionMode
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", userID).Scan(&id); err != nil {
		return err
	}
	if mode != ConnectionModeProxy {
		if _, err := tx.Exec(ctx, `UPDATE proxy_credentials SET revoked_at=now()
			WHERE user_id=$1 AND entitlement_id IS NOT NULL AND revoked_at IS NULL`, userID); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO user_connection_modes (user_id, mode)
		 VALUES ($1, $2)
		 ON CONFLICT (user_id) DO UPDATE
		   SET mode = EXCLUDED.mode, updated_at = now()`,
		userID, mode,
	)
	if err != nil {
		return fmt.Errorf("save connection mode: %w", err)
	}
	return tx.Commit(ctx)
}

func (r *Repository) Snapshot(
	ctx context.Context,
) ([]SnapshotItem, error) {
	if _, err := r.db.Exec(ctx, "SELECT promote_user_subscription(id) FROM users WHERE EXISTS (SELECT 1 FROM user_subscriptions WHERE user_id=users.id AND status='active' AND (expires_at<=now() OR (NOT unlimited_bandwidth AND used_bytes>=data_limit_bytes)))"); err != nil {
		return nil, fmt.Errorf("reconcile network snapshot: %w", err)
	}
	const query = `
		SELECT
			e.id,
			e.user_id,
			e.subscription_id,
			host(e.client_ip),
			s.plan_code,
			COALESCE(m.mode, 'gaming'),
			s.data_limit_bytes,
            s.unlimited_bandwidth,
			s.used_bytes,
			CASE WHEN s.unlimited_bandwidth THEN 0 ELSE GREATEST(s.data_limit_bytes - s.used_bytes, 0) END,
			s.expires_at
		FROM network_entitlements e
		JOIN user_subscriptions s ON s.id = e.subscription_id
		LEFT JOIN user_connection_modes m ON m.user_id = e.user_id
		WHERE e.status = 'active' AND EXISTS (SELECT FROM users u WHERE u.id=e.user_id AND u.account_status='active')
		  AND s.status = 'active'
		  AND s.starts_at <= now()
		  AND s.expires_at > now()
		  AND (s.unlimited_bandwidth OR s.used_bytes < s.data_limit_bytes)
          AND network_live(e.last_activity_at)
		ORDER BY e.client_ip, e.id
	`

	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("query network entitlement snapshot: %w", err)
	}
	defer rows.Close()

	items := make([]SnapshotItem, 0)
	for rows.Next() {
		var item SnapshotItem
		if err := rows.Scan(
			&item.EntitlementID,
			&item.UserID,
			&item.SubscriptionID,
			&item.ClientIP,
			&item.PlanCode,
			&item.ConnectionMode,
			&item.DataLimitBytes,
			&item.UnlimitedBandwidth,
			&item.UsedBytes,
			&item.RemainingBytes,
			&item.ExpiresAt,
		); err != nil {
			return nil, fmt.Errorf("scan network entitlement snapshot: %w", err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate network entitlement snapshot: %w", err)
	}

	return items, nil
}

func lockUsableSubscription(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
) (*subscriptionState, error) {
	const query = `
		SELECT
			id,
			plan_code,
			data_limit_bytes,
            unlimited_bandwidth,
			used_bytes,
			starts_at,
			expires_at
		FROM user_subscriptions
		WHERE user_id = $1
		  AND status = 'active'
		  AND starts_at <= now()
		  AND expires_at > now()
		  AND (unlimited_bandwidth OR used_bytes < data_limit_bytes)
		ORDER BY starts_at DESC
		LIMIT 1
		FOR UPDATE
	`

	var state subscriptionState
	err := tx.QueryRow(ctx, query, userID).Scan(
		&state.ID,
		&state.PlanCode,
		&state.DataLimitBytes,
		&state.UnlimitedBandwidth,
		&state.UsedBytes,
		&state.StartsAt,
		&state.ExpiresAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNoUsableSubscription
	}
	if err != nil {
		return nil, fmt.Errorf("lock usable subscription: %w", err)
	}

	return &state, nil
}

func currentEntitlementForUpdate(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
) (*Entitlement, error) {
	var result Entitlement
	err := tx.QueryRow(
		ctx,
		`SELECT
			id,
			subscription_id,
			host(client_ip),
			status,
			activated_at
		 FROM network_entitlements
		 WHERE user_id = $1
		   AND status = 'active' AND network_live(last_activity_at)
		 LIMIT 1
		 FOR UPDATE`,
		userID,
	).Scan(
		&result.ID,
		&result.SubscriptionID,
		&result.ClientIP,
		&result.Status,
		&result.ActivatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lock current entitlement: %w", err)
	}
	return &result, nil
}

func ensureClientIPAvailable(
	ctx context.Context,
	tx pgx.Tx,
	userID uuid.UUID,
	clientIP string,
) error {
	// The caller holds the advisory lock for this IP. Release only claims
	// that no longer qualify for the authoritative network snapshot.
	// Historical subscription and entitlement records remain intact.
	_, err := tx.Exec(ctx, `UPDATE network_entitlements e
		SET status = 'revoked', revoked_at = now(), updated_at = now()
		WHERE e.client_ip = $1::inet AND e.status = 'active'
		  AND (
			NOT network_live(e.last_activity_at)
			OR NOT EXISTS (
				SELECT 1 FROM user_subscriptions s
				WHERE s.id = e.subscription_id
				  AND s.status = 'active'
				  AND s.starts_at <= now()
				  AND s.expires_at > now()
				  AND (s.unlimited_bandwidth OR s.used_bytes < s.data_limit_bytes)
			)
		  )`, clientIP)
	if err != nil {
		return fmt.Errorf("revoke stale network entitlement: %w", err)
	}

	var ownerID uuid.UUID
	err = tx.QueryRow(
		ctx,
		`SELECT user_id
		 FROM network_entitlements
		 WHERE client_ip = $1::inet
		   AND status = 'active'
		 LIMIT 1
		 FOR UPDATE`,
		clientIP,
	).Scan(&ownerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check network entitlement client IP: %w", err)
	}
	if ownerID != userID {
		return ErrClientIPInUse
	}
	return nil
}

func remainingBytes(limit, used int64) int64 {
	if limit == 0 {
		return 0 // Unlimited has no finite remaining quota.
	}
	remaining := limit - used
	if remaining < 0 {
		return 0
	}
	return remaining
}

func isClientIPConflict(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "23505" &&
		pgErr.ConstraintName == "uq_network_entitlements_client_ip_active"
}

func (r *Repository) awaitBinding(ctx context.Context, e *Entitlement) (*Entitlement, error) {
	wait, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		var ready bool
		err := r.db.QueryRow(wait, `SELECT EXISTS(SELECT FROM active_proxy_ip_authorizations a JOIN ready_proxy_ip_nodes n ON n.id=c.proxy_node_id WHERE a.id=c.id) FROM proxy_credentials c WHERE c.entitlement_id=$1 AND c.proxy_node_id=$2 AND c.proxy_protocol=$3 AND c.revoked_at IS NULL AND (applied_at IS NOT NULL OR created_at>clock_timestamp()-interval '6 seconds')`, e.ID, e.ProxyNode, e.ProxyProtocol).Scan(&ready)
		if err != nil {
			return nil, ErrProxyUnavailable
		}
		if ready {
			return e, nil
		}
		select {
		case <-wait.Done():
			return nil, ErrProxyUnavailable
		case <-ticker.C:
		}
	}
}
