BEGIN;
CREATE TABLE financial_attempt (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 subscription_id uuid NOT NULL REFERENCES user_subscriptions,
 request_key text NOT NULL CHECK(btrim(request_key)<>''),
 method text NOT NULL,
 currency text NOT NULL,
 amount_minor bigint NOT NULL CHECK(amount_minor>=0),
 taxable_minor bigint NOT NULL CHECK(taxable_minor>=0),
 tax_bps integer NOT NULL CHECK(tax_bps BETWEEN 0 AND 10000),
 tax_minor bigint NOT NULL CHECK(tax_minor>=0),
 customer_fee bigint NOT NULL CHECK(customer_fee>=0),
 merchant_fee bigint NOT NULL CHECK(merchant_fee>=0),
 total_minor bigint NOT NULL CHECK(total_minor>=0),
 tax_version bigint REFERENCES financial_tax,
 fee_version bigint REFERENCES financial_fee,
 rate_id bigint REFERENCES financial_rate,
 base_code text REFERENCES financial_currency,
 base_minor bigint CHECK(base_minor>=0),
 payment_currency text NOT NULL CHECK(payment_currency=currency),
 gateway_code text NOT NULL,
 gateway_units bigint NOT NULL CHECK(gateway_units>=0),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz,
 UNIQUE(subscription_id,request_key),
 FOREIGN KEY(method,currency) REFERENCES financial_method,
 CHECK(customer_fee=0 OR merchant_fee=0),
 CHECK((base_code IS NULL)=(base_minor IS NULL)),
 CHECK(rate_id IS NULL OR (expires_at IS NOT NULL AND expires_at>created_at))
);
CREATE TABLE financial_capture (
 attempt_id uuid PRIMARY KEY REFERENCES financial_attempt,
 payment_id uuid UNIQUE NOT NULL REFERENCES payments,
 provider_reference text NOT NULL CHECK(btrim(provider_reference)<>''),
 provider_fee_minor bigint CHECK(provider_fee_minor>=0),
 conversion_fee_minor bigint CHECK(conversion_fee_minor>=0),
 settlement_currency text REFERENCES financial_currency,
 settlement_minor bigint CHECK(settlement_minor>=0),
 CHECK((settlement_currency IS NULL)=(settlement_minor IS NULL))
);
CREATE FUNCTION financial_match() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 PERFORM 1 FROM financial_attempt a JOIN payments p ON p.subscription_id=a.subscription_id
 JOIN user_subscriptions s ON s.id=a.subscription_id AND s.user_id=p.user_id
 WHERE a.id=NEW.attempt_id AND p.id=NEW.payment_id AND p.status='succeeded'
 AND p.currency=a.payment_currency AND p.amount_minor=a.total_minor
 AND p.method=CASE WHEN a.method='card' THEN 'card_to_card' ELSE a.method END
 FOR UPDATE OF p;
 IF NOT FOUND THEN RAISE EXCEPTION 'payment mismatch'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER match_payment BEFORE INSERT ON financial_capture FOR EACH ROW EXECUTE FUNCTION financial_match();
CREATE TABLE financial_refund (
 attempt_id uuid REFERENCES financial_capture,
 reference text CHECK(btrim(reference)<>''),
 currency text NOT NULL REFERENCES financial_currency,
 amount_minor bigint NOT NULL CHECK(amount_minor>0),
 recorded_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(attempt_id,reference)
);
CREATE FUNCTION financial_refund_limit() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE paid bigint;
BEGIN
 SELECT a.total_minor INTO STRICT paid FROM financial_capture c JOIN financial_attempt a ON a.id=c.attempt_id
 WHERE c.attempt_id=NEW.attempt_id AND a.currency=NEW.currency FOR UPDATE OF c;
 IF (SELECT coalesce(sum(amount_minor),0) FROM financial_refund WHERE attempt_id=NEW.attempt_id)+NEW.amount_minor>paid THEN
  RAISE EXCEPTION 'refund exceeds captured amount';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER check_refund BEFORE INSERT ON financial_refund FOR EACH ROW EXECUTE FUNCTION financial_refund_limit();
CREATE TRIGGER preserve_attempt BEFORE UPDATE OR DELETE ON financial_attempt FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TRIGGER preserve_capture BEFORE UPDATE OR DELETE ON financial_capture FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TRIGGER preserve_refund BEFORE UPDATE OR DELETE ON financial_refund FOR EACH ROW EXECUTE FUNCTION financial_immutable();

-- One row per capture. Aggregate settlement amounts only within settlement_currency.
CREATE VIEW financial_report AS
 SELECT a.id,p.completed_at,p.status,a.method,a.currency,a.total_minor,a.tax_minor,a.customer_fee,a.merchant_fee,
 a.total_minor-a.tax_minor-a.customer_fee sales_before_refunds,
 c.provider_fee_minor,c.conversion_fee_minor,c.settlement_currency,c.settlement_minor,
 a.base_code,a.base_minor,coalesce(r.refunded,0) refund_minor
 FROM financial_attempt a JOIN financial_capture c ON c.attempt_id=a.id JOIN payments p ON p.id=c.payment_id
 LEFT JOIN LATERAL (SELECT sum(amount_minor) refunded FROM financial_refund WHERE attempt_id=a.id) r ON true;
COMMIT;
