BEGIN;
CREATE TABLE financial_reservation (
 quote_id uuid PRIMARY KEY REFERENCES financial_quote,
 card_id uuid NOT NULL REFERENCES payment_cards,
 started_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE TRIGGER preserve_reservation BEFORE UPDATE OR DELETE ON financial_reservation FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE FUNCTION financial_receipt_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP<>'INSERT' AND NOT EXISTS(SELECT FROM financial_attempt WHERE subscription_id=OLD.subscription_id AND quote_id IS NOT NULL) THEN
  IF TG_OP='DELETE' THEN RETURN OLD; END IF;
  RETURN NEW;
 END IF;
 IF TG_OP='UPDATE' AND (OLD.status<>'pending_review' OR NEW.status NOT IN ('approved','rejected') OR
    (to_jsonb(OLD)-'status'-'reviewed_at') IS DISTINCT FROM (to_jsonb(NEW)-'status'-'reviewed_at')) THEN
  RAISE EXCEPTION 'immutable receipt';
 END IF;
 IF TG_OP='DELETE' THEN RAISE EXCEPTION 'immutable receipt'; END IF;
 IF TG_OP='INSERT' AND EXISTS(SELECT FROM financial_attempt a WHERE a.subscription_id=NEW.subscription_id AND a.quote_id IS NOT NULL)
 AND NOT EXISTS(SELECT FROM financial_attempt a JOIN financial_reservation r USING(quote_id)
   JOIN financial_quote q ON q.id=r.quote_id WHERE a.subscription_id=NEW.subscription_id AND r.card_id=NEW.payment_card_id
   AND q.user_id=NEW.user_id AND a.total_minor=NEW.payable_minor) THEN RAISE EXCEPTION 'receipt does not match transfer'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER receipt_finance_insert BEFORE INSERT ON card_transfer_receipts FOR EACH ROW EXECUTE FUNCTION financial_receipt_guard();
CREATE TRIGGER receipt_finance_lock BEFORE DELETE OR UPDATE ON card_transfer_receipts FOR EACH ROW
 WHEN (OLD.id IS NOT NULL) EXECUTE FUNCTION financial_receipt_guard();
CREATE UNIQUE INDEX financial_refund_bank_reference ON financial_refund(lower(btrim(reference)));
CREATE UNIQUE INDEX financial_settlement_bank_reference ON financial_settlement(lower(btrim(reference)));
CREATE OR REPLACE FUNCTION financial_bind(qid uuid,owner_id uuid,ids uuid[],discount_input text) RETURNS void LANGUAGE plpgsql AS $$
DECLARE q financial_quote; i integer; s user_subscriptions; part bigint; cumulative numeric:=0; denominator numeric; prev numeric; row_amount bigint;
BEGIN
 SELECT * INTO STRICT q FROM financial_quote WHERE id=qid AND user_id=owner_id AND (expires_at>clock_timestamp() OR EXISTS(SELECT FROM financial_reservation WHERE quote_id=qid))
 AND codes IS NOT NULL AND cardinality(codes)=cardinality(ids) AND discount_code=upper(btrim(discount_input));
 IF NOT EXISTS(SELECT FROM financial_method m JOIN payment_method_settings p USING(method)
 JOIN financial_currency c ON c.code=m.currency WHERE m.method='card' AND m.enabled AND p.enabled AND c.enabled AND m.currency=q.currency)
 THEN RAISE EXCEPTION 'disabled payment route'; END IF;
 INSERT INTO financial_submission(quote_id) VALUES(q.id);
 PERFORM 1 FROM user_subscriptions WHERE id=ANY(ids) ORDER BY id FOR UPDATE;
 denominator:=greatest(1,(q.breakdown->>'amount_minor')::numeric);
 FOR i IN 1..cardinality(ids) LOOP
  SELECT * INTO STRICT s FROM user_subscriptions WHERE id=ids[i] AND user_id=owner_id AND status='pending_payment' AND plan_code=q.codes[i];
  -- A reserved price cannot buy a different entitlement under a reused plan code.
  IF (q.breakdown->'pricing'->(i-1)) @> jsonb_build_object(
    'plan_id',s.plan_id,'duration_days',s.duration_days,'data_limit_bytes',s.data_limit_bytes,
    'unlimited_bandwidth',s.unlimited_bandwidth) IS NOT TRUE THEN
   RAISE EXCEPTION 'subscription terms differ from quote';
  END IF;
  IF EXISTS(SELECT FROM card_transfer_receipts WHERE subscription_id=s.id) THEN RAISE EXCEPTION 'already submitted'; END IF;
  UPDATE user_subscriptions SET price_minor=q.prices[i],currency=q.currency WHERE id=s.id;
  row_amount:=q.prices[i]-CASE WHEN i=1 THEN q.discount_minor ELSE 0 END;
  prev:=cumulative; cumulative:=cumulative+row_amount;
  -- Differences of cumulative shares preserve the single basket charge exactly.
  INSERT INTO financial_attempt(subscription_id,request_key,method,currency,amount_minor,taxable_minor,tax_bps,tax_minor,customer_fee,merchant_fee,total_minor,tax_version,fee_version,rate_id,base_code,base_minor,payment_currency,gateway_code,gateway_units,expires_at,quote_id,created_at)
  SELECT s.id,q.id::text,'card',q.currency,row_amount,
   financial_share(q.breakdown->>'taxable_minor',prev,cumulative,denominator),(q.breakdown->>'tax_bps')::integer,
   financial_share(q.breakdown->>'tax_minor',prev,cumulative,denominator),
   financial_share(q.breakdown->>'customer_fee',prev,cumulative,denominator),
   financial_share(q.breakdown->>'merchant_fee',prev,cumulative,denominator),
   financial_share(q.breakdown->>'total_minor',prev,cumulative,denominator),
   (q.breakdown->>'tax_version')::bigint,(q.breakdown->>'fee_version')::bigint,q.rate_id,q.base_code,
   financial_share(q.base_minor::text,prev,cumulative,denominator),q.currency,q.gateway_code,
   financial_share(q.gateway_units::text,prev,cumulative,denominator),q.expires_at,q.id,q.created_at;
 END LOOP;
END $$;
COMMIT;
