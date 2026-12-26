BEGIN;
LOCK TABLE financial_reservation IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN IF EXISTS(SELECT FROM financial_reservation) THEN RAISE EXCEPTION 'retain initiated payments'; END IF; END $$;
DROP TRIGGER receipt_finance_insert ON card_transfer_receipts;
DROP TRIGGER receipt_finance_lock ON card_transfer_receipts;
DROP FUNCTION financial_receipt_guard();
DROP INDEX financial_refund_bank_reference,financial_settlement_bank_reference;
CREATE OR REPLACE FUNCTION financial_bind(qid uuid,owner_id uuid,ids uuid[],discount_input text) RETURNS void LANGUAGE plpgsql AS $$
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
DROP TABLE financial_reservation;
COMMIT;
