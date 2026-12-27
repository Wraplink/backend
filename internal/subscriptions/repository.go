package subscriptions

import (
	"context"
	"errors"
	"fmt"
 "os"
 "backend/internal/emailnotifications"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	StatusPendingPayment = "pending_payment"
	StatusActive         = "active"
	StatusConfirmed      = "confirmed"
	StatusExpired        = "expired"
	StatusCancelled      = "cancelled"
)

type Subscription struct {
	ID             uuid.UUID  `json:"id"`
	OrderNumber    int64      `json:"orderNumber"`
	UserID         uuid.UUID  `json:"userId"`
	PlanID         uuid.UUID  `json:"planId"`
	PlanCode       string     `json:"planCode"`
	PlanName       string     `json:"planName"`
	PlanDescription string `json:"planDescription"`
	PriceMinor     int64      `json:"priceMinor"`
	Currency       string     `json:"currency"`
	DurationDays   int        `json:"durationDays"`
	DataLimitBytes int64      `json:"dataLimitBytes"`
 UnlimitedBandwidth bool `json:"unlimitedBandwidth"`
	UsedBytes      int64      `json:"usedBytes"`
	RemainingBytes int64      `json:"remainingBytes"`
	Status         string     `json:"status"`
	StartsAt       *time.Time `json:"startsAt,omitempty"`
	ExpiresAt      *time.Time `json:"expiresAt,omitempty"`
	ActivatedAt    *time.Time `json:"activatedAt,omitempty"`
	CancelledAt    *time.Time `json:"cancelledAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
	UpdatedAt      time.Time  `json:"updatedAt"`
}

type CreatePendingParams struct {
	UserID         uuid.UUID
	PlanID         uuid.UUID
	PlanCode       string
	PlanName       string
	PlanDescription string
	PriceMinor     int64
	Currency       string
	DurationDays   int
	DataLimitBytes int64
 UnlimitedBandwidth bool
}

type Repository struct {
	db *pgxpool.Pool
}

func NewRepository(db *pgxpool.Pool) *Repository {
	if db == nil {
		panic("subscriptions: nil database")
	}

	return &Repository{db: db}
}

func (r *Repository) CreatePending(
	ctx context.Context,
	params CreatePendingParams,
) (*Subscription, error) {
	const query = `
		INSERT INTO user_subscriptions (
			user_id,
			plan_id,
			plan_code,
			plan_name,
			plan_description,
			price_minor,
			currency,
			duration_days,
			data_limit_bytes,
            unlimited_bandwidth,
			status
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING
			id,
			order_number,
			user_id,
			plan_id,
			plan_code,
			plan_name,
			plan_description,
			price_minor,
			currency,
			duration_days,
			data_limit_bytes,
            unlimited_bandwidth,
			used_bytes,
			CASE WHEN unlimited_bandwidth THEN 0 ELSE GREATEST(data_limit_bytes - used_bytes, 0) END,
			status,
			starts_at,
			expires_at,
			activated_at,
			cancelled_at,
			created_at,
			updated_at
	`

	var result Subscription
 tx,err:=r.db.Begin(ctx)
 if err!=nil{return nil,fmt.Errorf("begin order creation: %w",err)}
 defer tx.Rollback(ctx)

 err = tx.QueryRow(
		ctx,
		query,
		params.UserID,
		params.PlanID,
		params.PlanCode,
		params.PlanName,
		params.PlanDescription,
		params.PriceMinor,
		params.Currency,
		params.DurationDays,
		params.DataLimitBytes,
        params.UnlimitedBandwidth,
		StatusPendingPayment,
	).Scan(
		&result.ID,
		&result.OrderNumber,
		&result.UserID,
		&result.PlanID,
		&result.PlanCode,
		&result.PlanName,
		&result.PlanDescription,
		&result.PriceMinor,
		&result.Currency,
		&result.DurationDays,
		&result.DataLimitBytes,
        &result.UnlimitedBandwidth,
		&result.UsedBytes,
		&result.RemainingBytes,
		&result.Status,
		&result.StartsAt,
		&result.ExpiresAt,
		&result.ActivatedAt,
		&result.CancelledAt,
		&result.CreatedAt,
		&result.UpdatedAt,
	)
	if err != nil {
		return nil, fmt.Errorf("create pending subscription: %w", err)
	}

	if os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED")=="true"{
 if _,err=emailnotifications.EnqueueTx(ctx,tx,params.UserID,"ORDER_CREATED",result.ID.String(),map[string]any{"subscriptionId":result.ID});err!=nil{return nil,fmt.Errorf("queue order email: %w",err)}
 }
 if err=tx.Commit(ctx);err!=nil{return nil,fmt.Errorf("commit order: %w",err)}
 return &result, nil
}

func (r *Repository) ListByUser(
	ctx context.Context,
	userID uuid.UUID,
) ([]Subscription, error) {
	if _, err := r.db.Exec(ctx, "SELECT promote_user_subscription($1)", userID); err != nil {return nil, fmt.Errorf("reconcile subscription queue: %w",err)}
	const query = `
		SELECT
			id,
			order_number,
			user_id,
			plan_id,
			plan_code,
			plan_name,
			plan_description,
			price_minor,
			currency,
			duration_days,
			data_limit_bytes,
            unlimited_bandwidth,
			used_bytes,
			CASE WHEN unlimited_bandwidth THEN 0 ELSE GREATEST(data_limit_bytes - used_bytes, 0) END,
			status,
			starts_at,
			expires_at,
			activated_at,
			cancelled_at,
			created_at,
			updated_at
		FROM user_subscriptions
		WHERE user_id = $1
		ORDER BY created_at DESC
	`

	rows, err := r.db.Query(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("list subscriptions: %w", err)
	}
	defer rows.Close()

	result := make([]Subscription, 0)

	for rows.Next() {
		var item Subscription

		if err := rows.Scan(
			&item.ID,
			&item.OrderNumber,
			&item.UserID,
			&item.PlanID,
			&item.PlanCode,
			&item.PlanName,
			&item.PlanDescription,
			&item.PriceMinor,
			&item.Currency,
			&item.DurationDays,
			&item.DataLimitBytes,
            &item.UnlimitedBandwidth,
			&item.UsedBytes,
			&item.RemainingBytes,
			&item.Status,
			&item.StartsAt,
			&item.ExpiresAt,
			&item.ActivatedAt,
			&item.CancelledAt,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan subscription: %w", err)
		}

		result = append(result, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate subscriptions: %w", err)
	}

	return result, nil
}

func (r *Repository) Current(
	ctx context.Context,
	userID uuid.UUID,
) (*Subscription, error) {
	if _, err := r.db.Exec(ctx, "SELECT promote_user_subscription($1)", userID); err != nil {return nil, fmt.Errorf("reconcile subscription queue: %w",err)}
	const query = `
		SELECT
			id,
			order_number,
			user_id,
			plan_id,
			plan_code,
			plan_name,
			plan_description,
			price_minor,
			currency,
			duration_days,
			data_limit_bytes,
            unlimited_bandwidth,
			used_bytes,
			CASE WHEN unlimited_bandwidth THEN 0 ELSE GREATEST(data_limit_bytes - used_bytes, 0) END,
			status,
			starts_at,
			expires_at,
			activated_at,
			cancelled_at,
			created_at,
			updated_at
		FROM user_subscriptions
		WHERE user_id = $1
		  AND status = $2
		  AND starts_at <= now()
		  AND expires_at > now()
		ORDER BY starts_at DESC
		LIMIT 1
	`

	var result Subscription

	err := r.db.QueryRow(ctx, query, userID, StatusActive).Scan(
		&result.ID,
		&result.OrderNumber,
		&result.UserID,
		&result.PlanID,
		&result.PlanCode,
		&result.PlanName,
		&result.PlanDescription,
		&result.PriceMinor,
		&result.Currency,
		&result.DurationDays,
		&result.DataLimitBytes,
        &result.UnlimitedBandwidth,
		&result.UsedBytes,
		&result.RemainingBytes,
		&result.Status,
		&result.StartsAt,
		&result.ExpiresAt,
		&result.ActivatedAt,
		&result.CancelledAt,
		&result.CreatedAt,
		&result.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get current subscription: %w", err)
	}

	return &result, nil
}

func (r *Repository) CancelPending(
	ctx context.Context,
	userID uuid.UUID,
	subscriptionID uuid.UUID,
) (bool, error) {
	const query = `
		UPDATE user_subscriptions
		SET
			status = $3,
			cancelled_at = now(),
			updated_at = now()
		WHERE id = $1
		  AND user_id = $2
		  AND status = $4
          AND NOT EXISTS (SELECT 1 FROM crypto_invoices WHERE subscription_id = $1 AND state NOT IN ('Expired','Failed'))
          AND NOT EXISTS (SELECT 1 FROM card_transfer_receipts WHERE subscription_id = $1 AND status = 'pending_review')
	`

	tx, err := r.db.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	// Wait for any concurrent checkout reservation before reading its invoice
	// or receipt in a fresh READ COMMITTED statement.
	if _, err = tx.Exec(ctx, "SELECT id FROM user_subscriptions WHERE id=$1 AND user_id=$2 FOR UPDATE", subscriptionID, userID); err != nil {
		return false, fmt.Errorf("lock pending subscription for cancellation: %w", err)
	}
	result, err := tx.Exec(
		ctx,
		query,
		subscriptionID,
		userID,
		StatusCancelled,
		StatusPendingPayment,
	)
	if err != nil {
		return false, fmt.Errorf("cancel pending subscription: %w", err)
	}

	changed := result.RowsAffected() == 1
	if changed && os.Getenv("WRAPLINK_EMAIL_NOTIFICATIONS_ENABLED") == "true" {
		if _, err = emailnotifications.EnqueueTx(ctx, tx, userID, "ORDER_CANCELLED", subscriptionID.String(), map[string]any{"subscriptionId": subscriptionID}); err != nil {
			return false, fmt.Errorf("queue cancellation email: %w", err)
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, err
	}
	return changed, nil
}


// AddUsage is intentionally not exposed through HTTP. The accounting/edge
// collector can call this method later when traffic deltas are reported.
func (r *Repository) AddUsage(
	ctx context.Context,
	subscriptionID uuid.UUID,
	bytes int64,
) error {
	if bytes <= 0 {
		return nil
	}

	const query = `
		UPDATE user_subscriptions
		SET
			used_bytes = used_bytes + $2,
			updated_at = now()
		WHERE id = $1
		  AND status = $3
	`

	_, err := r.db.Exec(ctx, query, subscriptionID, bytes, StatusActive)
	if err != nil {
		return fmt.Errorf("add subscription usage: %w", err)
	}

	return nil
}

// DB provides the shared pool to subscription lifecycle integrations.
func (r *Repository) DB() *pgxpool.Pool { return r.db }
