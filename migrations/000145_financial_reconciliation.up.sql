BEGIN;
CREATE TABLE financial_settlement (
 attempt_id uuid PRIMARY KEY REFERENCES financial_capture,
 reference text UNIQUE NOT NULL CHECK(btrim(reference)<>''),
 settlement_currency text NOT NULL REFERENCES financial_currency,
 settlement_minor bigint NOT NULL CHECK(settlement_minor>=0),
 provider_fee_minor bigint CHECK(provider_fee_minor>=0),
 conversion_fee_minor bigint CHECK(conversion_fee_minor>=0),
 recorded_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TRIGGER preserve_settlement BEFORE UPDATE OR DELETE ON financial_settlement FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TRIGGER settlement_log AFTER INSERT ON financial_settlement FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER refund_log AFTER INSERT ON financial_refund FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE FUNCTION financial_protect_paid() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_TABLE_NAME='payments' THEN
  IF EXISTS(SELECT FROM financial_capture WHERE payment_id=OLD.id)
   AND (OLD.amount_minor,OLD.currency,OLD.user_id,OLD.subscription_id,OLD.method,OLD.completed_at,OLD.status,OLD.provider_reference,OLD.idempotency_key)
   IS DISTINCT FROM (NEW.amount_minor,NEW.currency,NEW.user_id,NEW.subscription_id,NEW.method,NEW.completed_at,NEW.status,NEW.provider_reference,NEW.idempotency_key)
   THEN RAISE EXCEPTION 'captured payment is immutable'; END IF;
 ELSE
  IF EXISTS(SELECT FROM financial_attempt WHERE subscription_id=OLD.id)
   AND (OLD.price_minor,OLD.currency,OLD.user_id,OLD.plan_id) IS DISTINCT FROM (NEW.price_minor,NEW.currency,NEW.user_id,NEW.plan_id)
   THEN RAISE EXCEPTION 'quoted subscription is immutable'; END IF;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER preserve_paid BEFORE UPDATE ON payments FOR EACH ROW EXECUTE FUNCTION financial_protect_paid();
CREATE TRIGGER preserve_priced_order BEFORE UPDATE OF price_minor,currency,user_id,plan_id ON user_subscriptions FOR EACH ROW EXECUTE FUNCTION financial_protect_paid();
CREATE OR REPLACE VIEW financial_report AS
 SELECT a.id,p.completed_at,p.status,a.method,a.currency,a.total_minor,a.tax_minor,a.customer_fee,a.merchant_fee,
 a.total_minor-a.tax_minor-a.customer_fee sales_before_refunds,
 coalesce(c.provider_fee_minor,s.provider_fee_minor) provider_fee_minor,
 coalesce(c.conversion_fee_minor,s.conversion_fee_minor) conversion_fee_minor,
 coalesce(c.settlement_currency,s.settlement_currency) settlement_currency,
 coalesce(c.settlement_minor,s.settlement_minor) settlement_minor,
 a.base_code,a.base_minor,coalesce(r.refunded,0) refund_minor
 FROM financial_attempt a JOIN financial_capture c ON c.attempt_id=a.id JOIN payments p ON p.id=c.payment_id
 LEFT JOIN financial_settlement s ON s.attempt_id=a.id
 LEFT JOIN LATERAL (SELECT sum(amount_minor) refunded FROM financial_refund WHERE attempt_id=a.id) r ON true;
COMMIT;
