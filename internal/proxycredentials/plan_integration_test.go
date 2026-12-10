package proxycredentials

import (
	"os"
	"testing"

	"backend/internal/starterpolicy"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestFreeAndStarterPlanProxyAllowancePostgres(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not configured")
	}
	db, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	store := Store{DB: db}

	for _, source := range []string{"market", "starter"} {
		t.Run(source, func(t *testing.T) {
			ctx := t.Context()
			code := "proxy-plan-" + uuid.NewString()
			var user, plan uuid.UUID
			if err := db.QueryRow(ctx, `INSERT INTO users(email,full_name,account_status,email_verified)
				VALUES($1,'Proxy plan test','active',true) RETURNING id`, code+"@example.invalid").Scan(&user); err != nil {
				t.Fatal(err)
			}
			defer db.Exec(ctx, "DELETE FROM users WHERE id=$1", user)
			if err := db.QueryRow(ctx, `INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes,active)
				VALUES($1,'Proxy plan test',0,'USD',1,100,true) RETURNING id`, code).Scan(&plan); err != nil {
				t.Fatal(err)
			}
			defer db.Exec(ctx, "DELETE FROM plans WHERE id=$1", plan)
			defer db.Exec(ctx, "DELETE FROM user_subscriptions WHERE user_id=$1", user)
			defer db.Exec(ctx, "DELETE FROM free_plan_claims WHERE user_id=$1", user)

			var subscription uuid.UUID
			switch source {
			case "market":
				claim, err := (starterpolicy.MarketFreeStore{DB: db}).Claim(ctx, user, code)
				if err != nil {
					t.Fatal(err)
				}
				subscription = claim.SubscriptionID
			case "starter":
				policy := uuid.New()
				if _, err := db.Exec(ctx, `INSERT INTO starter_plan_policies(id,plan_id,enabled,priority,region)
					VALUES($1,$2,true,2147483647,$3)`, policy, plan, code); err != nil {
					t.Fatal(err)
				}
				defer db.Exec(ctx, "DELETE FROM starter_plan_policies WHERE id=$1", policy)
				claim, err := (starterpolicy.ReservationStore{DB: db}).ReserveVerified(ctx, user, code, true)
				if err != nil || claim.PlanID != plan {
					t.Fatalf("reserve starter offer: %+v %v", claim, err)
				}
				pendingCredential, err := store.Rotate(ctx, user)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := store.Validate(ctx, pendingCredential.ID.String(), pendingCredential.Password); err == nil {
					t.Fatal("reserved starter offer granted Proxy access before activation")
				}
				active, err := (starterpolicy.ActivationStore{DB: db}).Activate(ctx, user, claim.ClaimID)
				if err != nil {
					t.Fatal(err)
				}
				subscription = active.SubscriptionID
			}

			credential, err := store.Rotate(ctx, user)
			if err != nil {
				t.Fatal(err)
			}
			grant, err := store.Validate(ctx, credential.ID.String(), credential.Password)
			if err != nil || grant.SubscriptionID != subscription {
				t.Fatalf("active %s plan lacks Proxy access: %+v %v", source, grant, err)
			}
			node := "proxy-plan-test"
			allowance, err := store.Reserve(ctx, node, credential.ID, 150, uuid.New())
			if err != nil || allowance.Bytes != 100 || allowance.Unlimited {
				t.Fatalf("wrong %s allowance: %+v %v", source, allowance, err)
			}
			if err := store.Settle(ctx, node, allowance.ID, 70, 30); err != nil {
				t.Fatal(err)
			}
			if _, err := store.Reserve(ctx, node, credential.ID, 1, uuid.New()); err == nil {
				t.Fatalf("exhausted %s plan granted extra traffic", source)
			}
		})
	}
}
