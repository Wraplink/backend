package payments

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"strconv"
	"strings"
	"time"
)

// Retain the nine-argument card statement for existing callers and regression fixtures.
var saveQuoteSQL = strings.ReplaceAll(methodQuoteSQL, "$10", "'card'")

func auditCrypto(ctx context.Context, tx pgx.Tx, id, actor *uuid.UUID, event string, details any) error {
	_, err := tx.Exec(ctx, "INSERT INTO crypto_audit(invoice_id,actor,event,details) VALUES($1,$2,$3,$4)", id, actor, event, details)
	return err
}

// Serialize only database work. Gateway calls run after the reservation commits.
func (h *Handler) reserve(ctx context.Context, user, sub uuid.UUID, code string, p CryptoPolicy) (CryptoOrder, bool, error) {
	db := h.service.repository.db
	tx, err := db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return CryptoOrder{}, false, err
	}
	defer tx.Rollback(ctx)
	var o CryptoOrder
	var plan string
	var did *uuid.UUID
	err = tx.QueryRow(ctx, "SELECT plan_code FROM user_subscriptions WHERE id=$1 AND user_id=$2 AND status='pending_payment' FOR UPDATE", sub, user).Scan(&plan)
	if err != nil || requirePayablePlan(ctx, tx, sub) != nil {
		return o, false, invalidCrypto
	}
	err = tx.QueryRow(ctx, "SELECT id::text FROM crypto_invoices WHERE subscription_id=$1 AND state NOT IN ('Expired','Failed')", sub).Scan(&o.ID)
	if err == nil {
		return o, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return o, false, err
	}
	var enabled bool
	if tx.QueryRow(ctx, `SELECT m.enabled AND s.policy=$2::jsonb AND NOT EXISTS(SELECT FROM card_transfer_receipts WHERE subscription_id=$1) FROM payment_method_settings m CROSS JOIN crypto_settings s WHERE m.method='crypto' FOR SHARE OF m,s`, sub, p).Scan(&enabled) != nil || !enabled {
		return o, false, invalidCrypto
	}
	var price int64
	var rate *int64
	var expiry *time.Time
	err = tx.QueryRow(ctx, `SELECT v.amount_minor,v.rate_id,v.expires_at FROM financial_plan_prices v JOIN plans p ON p.id=v.plan_id
 JOIN financial_currency c ON c.code=v.currency JOIN financial_method m ON m.currency=c.code AND m.method=v.method
 JOIN user_subscriptions s ON s.plan_id=p.id AND s.id=$3 AND s.duration_days=p.duration_days AND s.data_limit_bytes=p.data_limit_bytes AND s.unlimited_bandwidth=p.unlimited_bandwidth
 WHERE p.code=$1 AND v.currency=$2 AND v.method='crypto' AND p.price_minor>0 AND m.unit_divisor=1 AND m.gateway_code=c.code AND m.gateway_decimals=c.decimals AND c.decimals=CASE WHEN c.code='IRR' THEN 0 ELSE 2 END`, plan, p.Currency, sub).Scan(&price, &rate, &expiry)
	if err != nil {
		return o, false, err
	}
	if code != "" {
		if err = tx.QueryRow(ctx, "SELECT id FROM discount_codes WHERE code=$1 FOR UPDATE", code).Scan(&did); err != nil {
			return o, false, err
		}
	}
	d, err := quoteDiscountTx(ctx, tx, user, price, p.Currency, code)
	if err != nil || d.PayableMinor <= 0 {
		return o, false, invalidCrypto
	}
	var raw []byte
	err = tx.QueryRow(ctx, methodQuoteSQL, user, d.PayableMinor, p.Currency, []string{plan}, []int64{price}, d.Code, d.DiscountMinor, rate, expiry, "crypto").Scan(&raw)
	if err != nil {
		return o, false, err
	}
	var quote struct {
		ID              uuid.UUID
		Total, Tax, Fee string
		Inclusive       bool
	}
	if json.Unmarshal(raw, &quote) != nil {
		return o, false, invalidCrypto
	}
	total, err := strconv.ParseInt(quote.Total, 10, 64)
	if err != nil || !withinLimits(total, p) {
		return o, false, invalidCrypto
	}
	id := uuid.New()
	o = CryptoOrder{id.String(), total, p}
	if _, err = tx.Exec(ctx, "INSERT INTO financial_submission(quote_id) VALUES($1)", quote.ID); err != nil {
		return o, false, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO crypto_invoices(id,subscription_id,user_id,price,discount,discount_id,fee,policy,quote_id,total,tax,inclusive) VALUES($1,$2,$3,$4,$5,$6,$7::text::bigint,$8,$9,$10,$11::text::bigint,$12)`, id, sub, user, price, d.DiscountMinor, did, quote.Fee, p, quote.ID, total, quote.Tax, quote.Inclusive)
	if err != nil {
		return o, false, err
	}
	if err = auditCrypto(ctx, tx, &id, &user, "Pending", nil); err != nil {
		return o, false, err
	}
	return o, true, tx.Commit(ctx)
}

func (h *Handler) reconcile(ctx context.Context, id uuid.UUID, actor *uuid.UUID) error {
	db := h.service.repository.db
	var o CryptoOrder
	var q CryptoQuote
	var user, sub uuid.UUID
	var rev, discount int64
	var did *uuid.UUID
	o.ID = id.String()
	err := db.QueryRow(ctx, `SELECT user_id,subscription_id,policy,total,discount_id,discount,gateway_id,address,due::text,rate::text,expires_at,revision FROM crypto_invoices WHERE id=$1 AND gateway_id IS NOT NULL`, id).Scan(&user, &sub, &o.Policy, &o.Minor, &did, &discount, &q.Gateway, &q.Address, &q.Due, &q.Rate, &q.Expires, &rev)
	if err != nil {
		return err
	}
	e, err := h.gateway.Inspect(ctx, o, q)
	if errors.Is(err, missingReceipt) {
		var prior bool
		if db.QueryRow(ctx, "SELECT EXISTS(SELECT FROM crypto_transfers WHERE invoice_id=$1)", id).Scan(&prior) != nil || !prior {
			return unavailable
		}
		e = Evidence{Reorg: true, Invalid: true, Paid: "0"}
	} else if errors.Is(err, invalidCrypto) {
		e = Evidence{Invalid: true, Paid: "0"}
	} else if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var state string
	var settled bool
	err = tx.QueryRow(ctx, `SELECT state,settled_at IS NOT NULL FROM crypto_invoices WHERE id=$1 AND revision=$2 FOR UPDATE`, id, rev).Scan(&state, &settled)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if actor != nil {
		if err = auditCrypto(ctx, tx, &id, actor, "Reconcile", nil); err != nil {
			return err
		}
	}
	var missing bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM crypto_transfers WHERE invoice_id=$1 AND NOT(txid=ANY(coalesce($2::text[],ARRAY[]::text[]))))`, id, e.Transactions).Scan(&missing); err != nil {
		return err
	}
	e.Reorg = e.Reorg || missing
	for _, hash := range e.Transactions {
		tag, err := tx.Exec(ctx, `INSERT INTO crypto_transfers(network,txid,invoice_id) VALUES($1,$2,$3) ON CONFLICT(network,txid) DO UPDATE SET invoice_id=excluded.invoice_id WHERE crypto_transfers.invoice_id=excluded.invoice_id`, o.Policy.Method, hash, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			e.Invalid = true
		}
	}
	path := transitions(state, o.Policy, q, e, time.Now())
	if len(path) > 0 && path[len(path)-1] == "Completed" {
		if settled {
			return invalidCrypto
		}
		// A competing order change or exhausted discount must never grant service.
		nested, err := tx.Begin(ctx)
		if err != nil {
			return err
		}
		if err = settleCrypto(ctx, nested, user, sub, o, q, did, discount); err != nil {
			if nested.Rollback(ctx) != nil {
				return err
			}
			if !errors.Is(err, invalidCrypto) {
				return err
			}
			path[len(path)-1] = "Manual Review"
		} else if err = nested.Commit(ctx); err != nil {
			return err
		}
	}
	for _, next := range path {
		if err = auditCrypto(ctx, tx, &id, actor, next, e); err != nil {
			return err
		}
		state = next
	}
	_, err = tx.Exec(ctx, `UPDATE crypto_invoices SET state=$2::crypto_state,revision=revision+1,paid=CASE WHEN $6 THEN paid ELSE $3::numeric END,confirmations=$4,
 settled_at=CASE WHEN $2='Completed' THEN coalesce(settled_at,now()) ELSE settled_at END,
 next_poll=CASE WHEN $2 IN ('Manual Review','Refunded') OR now()>expires_at+interval '7 days' THEN NULL WHEN $2 IN ('Completed','Expired') THEN now()+interval '10 minutes' ELSE now()+make_interval(secs=>$5) END WHERE id=$1`, id, state, e.Paid, e.Confirmations, int32(o.Policy.PollSeconds), e.Invalid)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func settleCrypto(ctx context.Context, tx pgx.Tx, user, sub uuid.UUID, o CryptoOrder, q CryptoQuote, did *uuid.UUID, discount int64) error {
	var locked uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT id FROM users WHERE id=$1 FOR UPDATE", user).Scan(&locked); err != nil {
		return err
	}
	if err := requirePayablePlan(ctx, tx, sub); err != nil {
		if errors.Is(err, ErrPlanUnavailable) {
			return invalidCrypto
		}
		return err
	}
	tag, err := tx.Exec(ctx, `UPDATE user_subscriptions SET status='confirmed',updated_at=now(),price_minor=i.price,currency=i.policy->>'Currency' FROM crypto_invoices i WHERE user_subscriptions.id=$1 AND user_subscriptions.user_id=$2 AND i.id=$3 AND i.subscription_id=user_subscriptions.id AND status='pending_payment'
 AND EXISTS(SELECT FROM financial_quote q WHERE q.id=i.quote_id AND (q.breakdown->'pricing'->0) @> jsonb_build_object(
 'plan_id',user_subscriptions.plan_id,'duration_days',user_subscriptions.duration_days,'data_limit_bytes',user_subscriptions.data_limit_bytes,'unlimited_bandwidth',user_subscriptions.unlimited_bandwidth)) AND NOT EXISTS(SELECT FROM card_transfer_receipts WHERE subscription_id=$1)`, sub, user, o.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return invalidCrypto
	}
	if did != nil {
		tag, err = tx.Exec(ctx, "UPDATE discount_codes SET redemptions=redemptions+1 WHERE id=$1 AND (max_redemptions IS NULL OR redemptions<max_redemptions)", *did)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return invalidCrypto
		}
		tag, err = tx.Exec(ctx, "INSERT INTO discount_redemptions(discount_id,user_id,subscription_id,amount_minor) VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING", *did, user, sub, discount)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return invalidCrypto
		}
	}
	tag, err = tx.Exec(ctx, `INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,provider_reference,completed_at) VALUES($1,$2,'crypto',$3,$4,'succeeded',$5,$6,now()) ON CONFLICT DO NOTHING`, user, sub, o.Minor, o.Policy.Currency, "crypto:"+o.ID, q.Gateway)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return invalidCrypto
	}
	tag, err = tx.Exec(ctx, `WITH attempt AS (
 INSERT INTO financial_attempt(subscription_id,request_key,method,currency,amount_minor,taxable_minor,tax_bps,tax_minor,customer_fee,merchant_fee,total_minor,tax_version,fee_version,rate_id,base_code,base_minor,payment_currency,gateway_code,gateway_units,expires_at,quote_id,created_at)
 SELECT i.subscription_id,i.id::text,'crypto',q.currency,(q.breakdown->>'amount_minor')::bigint,
 (q.breakdown->>'taxable_minor')::bigint,(q.breakdown->>'tax_bps')::integer,i.tax,i.fee,(q.breakdown->>'merchant_fee')::bigint,i.total,
 (q.breakdown->>'tax_version')::bigint,(q.breakdown->>'fee_version')::bigint,q.rate_id,q.base_code,q.base_minor,
 q.currency,q.gateway_code,q.gateway_units,q.expires_at,q.id,q.created_at
 FROM crypto_invoices i JOIN financial_quote q ON q.id=i.quote_id WHERE i.id=$1 AND q.user_id=i.user_id RETURNING id,subscription_id)
 INSERT INTO financial_capture(attempt_id,payment_id,provider_reference)
 SELECT a.id,p.id,p.provider_reference FROM attempt a JOIN payments p ON p.subscription_id=a.subscription_id
 WHERE p.method='crypto' AND p.status='succeeded' AND p.idempotency_key=$2`, o.ID, "crypto:"+o.ID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return invalidCrypto
	}
	_, err = tx.Exec(ctx, "SELECT promote_user_subscription($1)", user)
	return err
}

func (h *Handler) RunCrypto(ctx context.Context) {
	if h.gateway == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	db := h.service.repository.db
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Never issue a second create after an ambiguous response.
			_, _ = db.Exec(ctx, `WITH stalled AS (UPDATE crypto_invoices SET state='Manual Review',next_poll=NULL WHERE gateway_id IS NULL AND state='Pending' AND created_at<now()-interval '2 minutes' RETURNING id) INSERT INTO crypto_audit(invoice_id,event) SELECT id,'Manual Review' FROM stalled`)
			for n := 0; n < 10; n++ {
				var id uuid.UUID
				err := db.QueryRow(ctx, `UPDATE crypto_invoices SET next_poll=now()+interval '2 minutes' WHERE id=(SELECT id FROM crypto_invoices WHERE gateway_id IS NOT NULL AND next_poll<=now() ORDER BY next_poll FOR UPDATE SKIP LOCKED LIMIT 1) RETURNING id`).Scan(&id)
				if err != nil {
					break
				}
				run, cancel := context.WithTimeout(ctx, 45*time.Second)
				if h.reconcile(run, id, nil) != nil {
					_, _ = db.Exec(ctx, "INSERT INTO crypto_audit(invoice_id,event) VALUES($1,'Reconciliation unavailable')", id)
				}
				cancel()
			}
		}
	}
}
