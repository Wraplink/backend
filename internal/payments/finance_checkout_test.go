package payments

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCardQuoteIntegration(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("requires migrated test database")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	run := func(query string, args ...any) {
		t.Helper()
		if _, e := tx.Exec(ctx, query, args...); e != nil {
			t.Fatal(e)
		}
	}
	uid, pid := uuid.New(), uuid.New()
	run("INSERT INTO users(id,email,full_name) VALUES($1,$2,'test')", uid, uid.String()+"@example.test")
	run("INSERT INTO plans(id,code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,'test',100,'IRR',1,1)", pid, pid.String())
	ids := []uuid.UUID{uuid.New(), uuid.New()}
	for _, id := range ids {
		run("INSERT INTO user_subscriptions(id,user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes) VALUES($1,$2,$3,$4,'test',100,'IRR',1,1)", id, uid, pid, pid.String())
	}
	run("UPDATE financial_currency SET enabled=true,is_default=true,is_base=true WHERE code='IRR'")
	run("INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('card','IRR','IRR',0)")
	run("UPDATE financial_settings SET fees_enabled=true")
	run("INSERT INTO financial_fee(currency,enabled,fixed_minor,basis,payer) VALUES ('IRR',true,13,'order','customer')")
	var q struct {
		ID    string
		Total string
	}
	var raw []byte
	if err = tx.QueryRow(ctx, saveQuoteSQL, uid, int64(200), "IRR", []string{pid.String(), pid.String()}, []int64{100, 100}, "", int64(0), nil, nil).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal(raw, &q) != nil || q.Total != "213" {
		t.Fatal(string(raw))
	}
	provider := ManualCard{}
	if err = provider.Bind(ctx, tx, uid, ids, q.ID, ""); err != nil {
		t.Fatal(err)
	}
	run("INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at) SELECT $1,subscription_id,'card_to_card',total_minor,currency,'succeeded',subscription_id::text,now() FROM financial_attempt WHERE quote_id=$2", uid, uuid.MustParse(q.ID))
	var total int64
	if err = tx.QueryRow(ctx, "SELECT sum(r.customer_fee) FROM financial_report r JOIN financial_attempt a ON a.id=r.id WHERE a.quote_id=$1", uuid.MustParse(q.ID)).Scan(&total); err != nil || total != 13 {
		t.Fatalf("fee %d: %v", total, err)
	}
	if err = tx.QueryRow(ctx, financeReportSQL, nil, nil, "IRR", "", "").Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if provider.Bind(ctx, tx, uid, ids, q.ID, "") == nil {
		t.Fatal("duplicate quote accepted")
	}
}
