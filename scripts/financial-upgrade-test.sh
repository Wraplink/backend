#!/usr/bin/env bash
# Run only against an empty, disposable database. Refuse an existing installation.
set -euo pipefail
cd "$(dirname "$0")/.."
: "${FINANCE_TEST_DATABASE_URL:?provide an empty disposable test database}"
sql() { psql -X -qAt -v ON_ERROR_STOP=1 "$FINANCE_TEST_DATABASE_URL" "$@"; }
[[ "$(sql -c "SELECT count(*) FROM pg_tables WHERE schemaname='public'")" == 0 ]] || { echo 'Expected empty database' >&2; exit 1; }
for file in migrations/*.up.sql; do
  [[ "$file" < migrations/000139 ]] || break
  sql -f "$file"
done
sql <<'SQL'
INSERT INTO users(email,full_name) VALUES('finance-legacy@example.invalid','Legacy customer') RETURNING id AS uid \gset
INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES ('finance_old','test',100,'USD',1,1) RETURNING id AS pid \gset
INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes)
 VALUES(:'uid',:'pid','finance_old','test',100,'USD',1,1) RETURNING id AS sid \gset
INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at) VALUES(:'uid',:'sid','card_to_card',100,'USD','succeeded','old',now());
INSERT INTO wallet_accounts(user_id,currency,balance_minor) VALUES(:'uid','IRR',9223372036854775807);
CREATE VIEW legacy_inventory AS SELECT to_jsonb(p) item FROM payments p UNION ALL SELECT to_jsonb(s) FROM user_subscriptions s UNION ALL SELECT to_jsonb(w) FROM wallet_accounts w UNION ALL SELECT to_jsonb(p) FROM plans p;
CREATE TABLE before_finance AS SELECT * FROM legacy_inventory;
SQL
apply_finance() { for f in migrations/*.up.sql; do [[ "$f" < migrations/000139 ]] || sql -f "$f"; done; }
apply_finance
for f in $(printf '%s\n' migrations/*.down.sql | sort -r); do
  [[ "$f" < migrations/000139 ]] && break
  sql -f "$f"
done
apply_finance
sql -f scripts/financial-test.sql
sql <<'SQL'
DO $$ BEGIN
 ASSERT NOT EXISTS ((TABLE legacy_inventory EXCEPT ALL TABLE before_finance) UNION ALL (TABLE before_finance EXCEPT ALL TABLE legacy_inventory));
 ASSERT NOT EXISTS(SELECT FROM financial_settings WHERE multicurrency OR tax_enabled OR fees_enabled);
END $$;
INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('card','USD','USD',2);
INSERT INTO financial_attempt(subscription_id,request_key,method,currency,amount_minor,taxable_minor,tax_bps,tax_minor,customer_fee,merchant_fee,total_minor,payment_currency,gateway_code,gateway_units)
 SELECT subscription_id,'race','card','USD',100,0,0,0,0,0,100,'USD','USD',100 FROM payments WHERE idempotency_key='old';
INSERT INTO financial_capture SELECT a.id,p.id,'race' FROM financial_attempt a JOIN payments p USING(subscription_id);
SQL
refund() { sql -c "BEGIN; INSERT INTO financial_refund SELECT attempt_id,'$1','USD',60,now() FROM financial_capture; SELECT pg_sleep(0.2); COMMIT;"; }
refund first & a=$!
refund second & b=$!
n=0
if wait "$a"; then n=$((n+1)); fi
if wait "$b"; then n=$((n+1)); fi
[[ "$n" == 1 && "$(sql -c 'SELECT sum(amount_minor) FROM financial_refund')" == 60 ]]
echo 'Legacy upgrade, rollback, replay and refund race passed'
