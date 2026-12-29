package payments

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Only use a disposable migrated test database. Real commits are needed to
// exercise serializable conflicts and observe the final ledger from a new query.
func TestWalletPaymentPostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated test database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if db.Config().ConnConfig.Database != "wraplink_test" {
		t.Skip("requires disposable wraplink_test")
	}
	svc := NewService(NewRepository(db))
	for _, tc := range []struct {
		name       string
		balance, n int
		queued     bool
	}{
		{"retry", 10000, 1, false}, {"concurrent", 10000, 8, false}, {"insufficient", 5399, 1, false}, {"queued", 10000, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(query string, args ...any) {
				t.Helper()
				if _, err := db.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			uid, pid, sub := uuid.New(), uuid.New(), uuid.New()
			run("INSERT INTO users(id,email,full_name) VALUES($1,$2,'test')", uid, uid.String()+"@example.invalid")
			run("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes,active) VALUES($1,$2,'test',5400,'IRR',30,1024,true)", pid, pid.String())
			run("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,$4,'test',5400,'IRR',30,1024)", sub, uid, pid, pid.String())
			if tc.queued {
				run("INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes,status,starts_at,expires_at,activated_at) VALUES($1,$2,$3,'test',5400,'IRR',30,1024,'active',now(),now()+interval '1 day',now())", uid, pid, pid.String())
			}
			run("INSERT INTO wallet_accounts(user_id,currency,balance_minor) VALUES($1,'IRR',$2)", uid, tc.balance)
			run("INSERT INTO wallet_transactions(user_id,currency,direction,reason,amount_minor,balance_after_minor,idempotency_key) VALUES($1,'IRR','credit','deposit',$2,$2,'seed')", uid, tc.balance)
			type outcome struct {
				r   *PaymentResult
				err error
			}
			start := make(chan struct{})
			done := make(chan outcome, tc.n)
			pay := func() outcome { r, e := svc.PaySubscriptionWithWallet(ctx, uid, sub, "same-key"); return outcome{r, e} }
			for i := 0; i < tc.n; i++ {
				go func() { <-start; done <- pay() }()
			}
			close(start)
			var id uuid.UUID
			check := func(o outcome) {
				t.Helper()
				if tc.balance < 5400 {
					if !errors.Is(o.err, ErrInsufficientWalletBalance) {
						t.Fatalf("expected insufficient funds, got %v", o.err)
					}
					return
				}
				if o.err != nil {
					var pg *pgconn.PgError
					if errors.As(o.err, &pg) {
						t.Fatalf("PostgreSQL SQLSTATE=%s constraint=%s", pg.Code, pg.ConstraintName)
					}
					t.Fatalf("wallet SQLSTATE=none: %v", o.err)
				}
				if tc.queued {
					if o.r.SubscriptionStatus != "confirmed" || o.r.StartsAt != nil || o.r.ExpiresAt != nil {
						t.Fatal("queued plan was activated early")
					}
				} else if o.r.SubscriptionStatus != "active" || o.r.StartsAt == nil || o.r.ExpiresAt == nil || !o.r.ExpiresAt.After(*o.r.StartsAt) {
					t.Fatal("invalid active dates")
				}
				if id == uuid.Nil {
					id = o.r.Payment.ID
				}
				if id == uuid.Nil || id != o.r.Payment.ID || o.r.SubscriptionID != sub || o.r.Payment.Status != "succeeded" {
					t.Fatal("different payment on replay")
				}
			}
			for i := 0; i < tc.n; i++ {
				check(<-done)
			}
			check(pay())
			var balance, debits, paid, active, linked int
			var status string
			err := db.QueryRow(ctx, `SELECT balance_minor,
 (SELECT count(*) FROM wallet_transactions WHERE user_id=$1 AND direction='debit'),
 (SELECT count(*) FROM payments WHERE user_id=$1),
 (SELECT count(*) FROM user_subscriptions WHERE user_id=$1 AND status='active'),
 (SELECT count(*) FROM payments p JOIN wallet_transactions w ON w.payment_id=p.id WHERE p.user_id=$1 AND p.subscription_id=$2 AND p.id=$3 AND p.status='succeeded' AND p.amount_minor=5400 AND p.currency='IRR' AND w.direction='debit' AND w.amount_minor=5400 AND w.balance_after_minor=4600),
 (SELECT status FROM user_subscriptions WHERE id=$2)
 FROM wallet_accounts WHERE user_id=$1 AND currency='IRR'`, uid, sub, id).Scan(&balance, &debits, &paid, &active, &linked, &status)
			if err != nil {
				t.Fatal(err)
			}
			want, count, state := 4600, 1, "active"
			if tc.queued {
				state = "confirmed"
			}
			if tc.balance < 5400 {
				want, count, state = tc.balance, 0, "pending_payment"
			}
			if balance != want || debits != count || paid != count || linked != count || active != count || status != state {
				t.Fatalf("balance=%d debits=%d payments=%d linked=%d active=%d status=%s", balance, debits, paid, linked, active, status)
			}
		})
	}
}
