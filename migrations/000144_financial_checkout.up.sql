BEGIN;
ALTER TABLE financial_rate ADD COLUMN effective_at timestamptz;
ALTER TABLE financial_method ADD COLUMN enabled boolean NOT NULL DEFAULT true;
ALTER TABLE financial_price ADD COLUMN enabled boolean NOT NULL DEFAULT true;
CREATE TABLE financial_tax_profile (
 user_id uuid PRIMARY KEY REFERENCES users, jurisdiction text, exempt boolean NOT NULL DEFAULT false
);
CREATE TRIGGER profile_log AFTER INSERT OR UPDATE OR DELETE ON financial_tax_profile FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TABLE financial_quote (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(), user_id uuid NOT NULL REFERENCES users,
 codes text[] NOT NULL CHECK(cardinality(codes) BETWEEN 1 AND 100),
 prices bigint[] NOT NULL, currency text NOT NULL REFERENCES financial_currency,
 discount_code text NOT NULL, discount_minor bigint NOT NULL CHECK(discount_minor>=0),
 breakdown jsonb NOT NULL, rate_id bigint REFERENCES financial_rate,
 base_code text REFERENCES financial_currency, base_minor bigint CHECK(base_minor>=0),
 gateway_code text NOT NULL, gateway_units bigint NOT NULL CHECK(gateway_units>=0),
 created_at timestamptz NOT NULL DEFAULT statement_timestamp(), expires_at timestamptz NOT NULL CHECK(expires_at>created_at),
 CHECK(cardinality(codes)=cardinality(prices))
);
CREATE INDEX financial_quote_owner ON financial_quote(user_id,expires_at);
CREATE TRIGGER preserve_quote BEFORE UPDATE OR DELETE ON financial_quote FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TABLE financial_submission (
 quote_id uuid PRIMARY KEY REFERENCES financial_quote, submitted_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TRIGGER preserve_submission BEFORE UPDATE OR DELETE ON financial_submission FOR EACH ROW EXECUTE FUNCTION financial_immutable();
ALTER TABLE financial_attempt ADD COLUMN quote_id uuid REFERENCES financial_quote;
CREATE UNIQUE INDEX financial_one_order_attempt ON financial_attempt(subscription_id) WHERE quote_id IS NOT NULL;
CREATE FUNCTION financial_capture_card() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.status='succeeded' AND NEW.method='card_to_card' THEN
  INSERT INTO financial_capture(attempt_id,payment_id,provider_reference)
   SELECT id,NEW.id,NEW.idempotency_key FROM financial_attempt WHERE subscription_id=NEW.subscription_id AND quote_id IS NOT NULL;
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER capture_card AFTER INSERT ON payments FOR EACH ROW EXECUTE FUNCTION financial_capture_card();
CREATE OR REPLACE VIEW financial_plan_prices AS
SELECT p.id plan_id,c.code currency,x.amount_minor,m.method,
 CASE WHEN f.price_minor IS NULL THEN r.id END rate_id,
 CASE WHEN f.price_minor IS NULL THEN coalesce(r.effective_at,r.observed_at) + make_interval(secs=>s.max_age_seconds) END expires_at
FROM plans p JOIN financial_currency b ON b.code=p.currency AND b.enabled
JOIN financial_settings flags ON flags.multicurrency OR flags.tax_enabled OR flags.fees_enabled
JOIN financial_currency c ON c.enabled AND (flags.multicurrency OR (c.code=b.code AND c.is_default))
JOIN financial_method m ON m.currency=c.code AND m.enabled
JOIN payment_method_settings pm ON pm.method=m.method AND pm.enabled
LEFT JOIN financial_price f ON f.plan_id=p.id AND flags.multicurrency AND f.enabled AND f.currency=c.code
LEFT JOIN financial_source s ON s.base=b.code AND s.currency=c.code
LEFT JOIN LATERAL (
 SELECT * FROM financial_rate h WHERE h.base=s.base AND h.currency=s.currency AND h.source=s.provider
 AND coalesce(h.effective_at,h.observed_at)<=statement_timestamp()
 AND coalesce(h.effective_at,h.observed_at)>statement_timestamp()-make_interval(secs=>s.max_age_seconds)
 ORDER BY coalesce(h.effective_at,h.observed_at) DESC,h.id DESC LIMIT 1
) r ON true
CROSS JOIN LATERAL (
 SELECT coalesce(f.price_minor,CASE WHEN b.code=c.code THEN p.price_minor
 ELSE financial_round(p.price_minor*r.rate*power(10::numeric,c.decimals),power(10::numeric,b.decimals),c.increment_minor) END) amount_minor
) x
WHERE p.active AND p.archived_at IS NULL AND (p.publish_at IS NULL OR p.publish_at<=statement_timestamp())
 AND (p.price_minor=0 OR x.amount_minor>0)
 AND x.amount_minor%c.increment_minor=0
 AND mod(x.amount_minor*power(10::numeric,m.gateway_decimals),m.unit_divisor*power(10::numeric,c.decimals))=0
 AND div(x.amount_minor*power(10::numeric,m.gateway_decimals),m.unit_divisor*power(10::numeric,c.decimals)) BETWEEN m.min_units AND m.max_units;
CREATE FUNCTION financial_bind(qid uuid,owner_id uuid,ids uuid[],discount_input text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE q financial_quote; i integer; s user_subscriptions; part bigint; cumulative numeric:=0; denominator numeric; prev numeric; row_amount bigint;
BEGIN
 SELECT * INTO STRICT q FROM financial_quote WHERE id=qid AND user_id=owner_id AND expires_at>clock_timestamp()
 AND codes IS NOT NULL AND cardinality(codes)=cardinality(ids) AND discount_code=upper(btrim(discount_input));
 IF NOT EXISTS(SELECT FROM financial_method m JOIN payment_method_settings p USING(method)
 JOIN financial_currency c ON c.code=m.currency WHERE m.method='card' AND m.enabled AND p.enabled AND c.enabled AND m.currency=q.currency)
 THEN RAISE EXCEPTION 'disabled payment route'; END IF;
 INSERT INTO financial_submission(quote_id) VALUES(q.id);
 PERFORM 1 FROM user_subscriptions WHERE id=ANY(ids) ORDER BY id FOR UPDATE;
 denominator:=greatest(1,(q.breakdown->>'amount_minor')::numeric);
 FOR i IN 1..cardinality(ids) LOOP
  SELECT * INTO STRICT s FROM user_subscriptions WHERE id=ids[i] AND user_id=owner_id AND status='pending_payment' AND plan_code=q.codes[i];
  IF EXISTS(SELECT FROM card_transfer_receipts WHERE subscription_id=s.id) THEN RAISE EXCEPTION 'already submitted'; END IF;
  UPDATE user_subscriptions SET price_minor=q.prices[i],currency=q.currency WHERE id=s.id;
  row_amount:=q.prices[i]-CASE WHEN i=1 THEN q.discount_minor ELSE 0 END;
  prev:=cumulative; cumulative:=cumulative+row_amount;
  -- Differences of cumulative shares preserve the single basket charge exactly.
  INSERT INTO financial_attempt(subscription_id,request_key,method,currency,amount_minor,taxable_minor,tax_bps,tax_minor,customer_fee,merchant_fee,total_minor,tax_version,fee_version,rate_id,base_code,base_minor,payment_currency,gateway_code,gateway_units,expires_at,quote_id)
  SELECT s.id,q.id::text,'card',q.currency,row_amount,
   financial_share(q.breakdown->>'taxable_minor',prev,cumulative,denominator),(q.breakdown->>'tax_bps')::integer,
   financial_share(q.breakdown->>'tax_minor',prev,cumulative,denominator),
   financial_share(q.breakdown->>'customer_fee',prev,cumulative,denominator),
   financial_share(q.breakdown->>'merchant_fee',prev,cumulative,denominator),
   financial_share(q.breakdown->>'total_minor',prev,cumulative,denominator),
   (q.breakdown->>'tax_version')::bigint,(q.breakdown->>'fee_version')::bigint,q.rate_id,q.base_code,
   financial_share(q.base_minor::text,prev,cumulative,denominator),q.currency,q.gateway_code,
   financial_share(q.gateway_units::text,prev,cumulative,denominator),q.expires_at,q.id;
 END LOOP;
END $$;
CREATE FUNCTION financial_share(value_text text,previous numeric,current_sum numeric,denominator numeric)
RETURNS bigint LANGUAGE sql IMMUTABLE STRICT AS $$
 SELECT (div(value_text::numeric*current_sum,denominator)-div(value_text::numeric*previous,denominator))::bigint
$$;
COMMIT;
