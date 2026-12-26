\set ON_ERROR_STOP on
BEGIN;
DO $$
DECLARE pid uuid;
BEGIN
 ASSERT financial_round(5,2,1)=3 AND financial_round(14,1,10)=10;
 BEGIN PERFORM financial_round(9223372036854775808,1,1); RAISE EXCEPTION 'overflow accepted'; EXCEPTION WHEN numeric_value_out_of_range THEN NULL; END;
 ASSERT NOT EXISTS(SELECT FROM financial_plan_prices);
 UPDATE financial_settings SET multicurrency=true;
 UPDATE financial_currency SET enabled=true,is_base=code='IRR',is_default=code='USD' WHERE code IN ('IRR','USD');
 BEGIN UPDATE financial_currency SET is_base=true WHERE code='USD'; RAISE EXCEPTION 'two bases'; EXCEPTION WHEN unique_violation THEN NULL; END;
 INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES ('finance_test','test',1250,'IRR',1,1) RETURNING id INTO pid;
 INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('card','USD','USD',2);
 INSERT INTO financial_source VALUES ('IRR','USD','manual',60,3600);
 INSERT INTO financial_rate(base,currency,source,rate,observed_at) VALUES('IRR','USD','manual',0.001,now()-interval '2 hours');
 ASSERT NOT EXISTS(SELECT FROM financial_plan_prices WHERE plan_id=pid);
 INSERT INTO financial_rate(base,currency,source,rate,observed_at) VALUES('IRR','USD','manual',0.001,now());
 ASSERT (SELECT amount_minor=125 AND rate_id IS NOT NULL FROM financial_plan_prices WHERE plan_id=pid);
 INSERT INTO financial_price VALUES(pid,'USD',222);
 ASSERT (SELECT amount_minor=222 AND rate_id IS NULL FROM financial_plan_prices WHERE plan_id=pid);
 UPDATE payment_method_settings SET enabled=false WHERE method='card';
 ASSERT NOT EXISTS(SELECT FROM financial_plan_prices WHERE plan_id=pid);
END $$;
ROLLBACK;
BEGIN;
DO $$
BEGIN
 UPDATE financial_currency SET enabled=true,is_default=true WHERE code='USD';
 INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('card','USD','USD',2);
 INSERT INTO financial_tax(name,enabled,bps,inclusive,tax_fee) VALUES('test',true,1000,false,true);
 INSERT INTO financial_fee(enabled,bps,basis,payer) VALUES(true,100,'order','customer');
 ASSERT (SELECT total_minor=1000 FROM financial_calculate(1000,'USD','card',NULL,false));
 UPDATE financial_settings SET tax_enabled=true,fees_enabled=true;
 ASSERT (SELECT total_minor=1111 AND tax_minor=101 FROM financial_calculate(1000,'USD','card',NULL,false));
 INSERT INTO financial_tax(jurisdiction,name,enabled,bps,inclusive,tax_fee) VALUES('X','test',true,1000,true,false);
 INSERT INTO financial_fee(currency,enabled,bps,fixed_minor,minimum_minor,maximum_minor,basis,payer)
 VALUES('USD',true,100,10,15,25,'net','customer');
 ASSERT (SELECT total_minor=1120 AND tax_minor=100 FROM financial_calculate(1100,'USD','card','X',false));
 ASSERT (SELECT total_minor=115 FROM financial_calculate(100,'USD','card','X',true));
 ASSERT (SELECT total_minor=5025 FROM financial_calculate(5000,'USD','card','X',true));
 INSERT INTO financial_fee(method,enabled,bps,basis,payer) VALUES('card',true,200,'gross','merchant');
 ASSERT (SELECT total_minor=1100 AND merchant_fee=22 AND customer_fee=0 FROM financial_calculate(1000,'USD','card',NULL,false));
END $$;
ROLLBACK;
BEGIN;
DO $$
DECLARE u uuid; p uuid; s uuid; a uuid; pay uuid;
BEGIN
 INSERT INTO users(email,full_name) VALUES(gen_random_uuid()::text||'@example.test','Finance test') RETURNING id INTO u;
 INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES ('finance_test','test',100,'IRR',1,1) RETURNING id INTO p;
 INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes)
 VALUES(u,p,'finance_test','test',100,'IRR',1,1) RETURNING id INTO s;
 UPDATE financial_currency SET enabled=true,is_default=true WHERE code='IRR';
 INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals,unit_divisor) VALUES('card','IRR','IRT',0,10);
 ASSERT (SELECT total_minor=100 FROM financial_calculate(100,'IRR','card',NULL,false));
 BEGIN PERFORM financial_calculate(101,'IRR','card',NULL,false); ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 INSERT INTO financial_attempt(subscription_id,request_key,method,currency,amount_minor,taxable_minor,tax_bps,tax_minor,customer_fee,merchant_fee,total_minor,payment_currency,gateway_code,gateway_units)
 VALUES(s,'one','card','IRR',100,0,0,0,0,0,100,'IRR','IRT',10) RETURNING id INTO a;
 INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at)
 VALUES(u,s,'card_to_card',99,'IRR','succeeded','one',now()) RETURNING id INTO pay;
 BEGIN INSERT INTO financial_capture VALUES(a,pay,'one'); ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 UPDATE payments SET amount_minor=100 WHERE id=pay;
 INSERT INTO financial_capture VALUES(a,pay,'one');
 BEGIN INSERT INTO financial_capture VALUES(a,pay,'one'); ASSERT false; EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN UPDATE payments SET provider_reference='rewritten' WHERE id=pay; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 BEGIN UPDATE payments SET idempotency_key='rewritten' WHERE id=pay; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 BEGIN UPDATE payments SET amount_minor=77 WHERE id=pay; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 BEGIN UPDATE user_subscriptions SET currency='USD' WHERE id=s; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 INSERT INTO financial_settlement VALUES(a,'bank-01','USD',3,1,2);
 BEGIN INSERT INTO financial_settlement VALUES(a,'bank-02','USD',3,1,2); ASSERT false; EXCEPTION WHEN unique_violation THEN NULL; END;
 ASSERT (SELECT settlement_currency='USD' AND settlement_minor=3 AND provider_fee_minor=1 AND conversion_fee_minor=2 FROM financial_report WHERE id=a);
 INSERT INTO financial_refund VALUES(a,'part','IRR',40);
 BEGIN INSERT INTO financial_refund VALUES(a,'PART','IRR',40); ASSERT false; EXCEPTION WHEN unique_violation THEN NULL; END;
 BEGIN INSERT INTO financial_refund VALUES(a,'wrong','USD',1); ASSERT false; EXCEPTION WHEN no_data_found THEN NULL; END;
 BEGIN INSERT INTO financial_refund VALUES(a,'excess','IRR',61); ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 INSERT INTO financial_refund VALUES(a,'rest','IRR',60);
 ASSERT (SELECT refund_minor=100 AND sales_before_refunds=100 FROM financial_report WHERE id=a);
 BEGIN UPDATE financial_attempt SET amount_minor=1 WHERE id=a; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
END $$;
ROLLBACK;
BEGIN;
DO $$
DECLARE u uuid; p uuid; s uuid; card uuid; q uuid; expired uuid; receipt uuid; pay uuid; snapshot jsonb;
BEGIN
 INSERT INTO users(email,full_name) VALUES(gen_random_uuid()::text||'@example.test','Quote test') RETURNING id INTO u;
 INSERT INTO plans(code,name,price_minor,currency,duration_days,data_limit_bytes) VALUES ('finance_quote','test',200,'USD',1,1) RETURNING id INTO p;
 INSERT INTO user_subscriptions(user_id,plan_id,plan_code,plan_name,price_minor,currency,duration_days,data_limit_bytes)
 VALUES(u,p,'finance_quote','test',200,'USD',1,1) RETURNING id INTO s;
 INSERT INTO payment_cards(card_number,cardholder_name,bank_name) VALUES('0000000000000001','Test','Test') RETURNING id INTO card;
 UPDATE financial_currency SET enabled=true,is_default=code='USD',is_base=code='USD' WHERE code IN ('USD','EUR');
 INSERT INTO financial_method(method,currency,gateway_code,gateway_decimals) VALUES('card','EUR','EUR',2);
 UPDATE financial_settings SET multicurrency=true,tax_enabled=true,fees_enabled=true;
 INSERT INTO financial_tax(name,enabled,bps,inclusive,tax_fee) VALUES ('Test',true,1000,false,false);
 INSERT INTO financial_fee(currency,enabled,fixed_minor,basis,payer) VALUES ('EUR',true,5,'order','customer');
 -- Existing discount service has already reduced 200 to 150.
 SELECT to_jsonb(f) INTO snapshot FROM financial_calculate(150,'EUR','card',NULL,false) f;
 ASSERT snapshot->>'total_minor'='170';
 snapshot:=snapshot||jsonb_build_object('pricing',jsonb_build_array(jsonb_build_object(
  'plan_id',p,'duration_days',1,'data_limit_bytes',1,'unlimited_bandwidth',false)));
 INSERT INTO financial_quote(user_id,codes,prices,currency,discount_code,discount_minor,breakdown,gateway_code,gateway_units,created_at,expires_at)
 VALUES(u,ARRAY['finance_quote'],ARRAY[200],'EUR','SAVE',50,snapshot,'EUR',170,now()-interval '2 hours',now()-interval '1 hour') RETURNING id INTO expired;
 BEGIN PERFORM financial_bind(expired,u,ARRAY[s],'SAVE'); ASSERT false; EXCEPTION WHEN no_data_found THEN NULL; END;
 INSERT INTO financial_quote(user_id,codes,prices,currency,discount_code,discount_minor,breakdown,gateway_code,gateway_units,expires_at)
 VALUES(u,ARRAY['finance_quote'],ARRAY[200],'EUR','SAVE',50,snapshot,'EUR',170,now()+interval '10 minutes') RETURNING id INTO q;
 BEGIN PERFORM financial_bind(q,gen_random_uuid(),ARRAY[s],'SAVE'); ASSERT false; EXCEPTION WHEN no_data_found THEN NULL; END;
 BEGIN PERFORM financial_bind(q,u,ARRAY[s],'OTHER'); ASSERT false; EXCEPTION WHEN no_data_found THEN NULL; END;
 INSERT INTO financial_reservation(quote_id,card_id) VALUES(q,card);
 INSERT INTO financial_tax(name,enabled,bps,inclusive,tax_fee) VALUES ('Changed',true,2000,false,false);
 UPDATE plans SET price_minor=500 WHERE id=p;
 UPDATE user_subscriptions SET duration_days=365 WHERE id=s;
 BEGIN PERFORM financial_bind(q,u,ARRAY[s],'SAVE'); ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 ASSERT NOT EXISTS(SELECT FROM financial_submission WHERE quote_id=q);
 UPDATE user_subscriptions SET duration_days=1 WHERE id=s;
 PERFORM financial_bind(q,u,ARRAY[s],'SAVE');
 ASSERT (SELECT currency='EUR' AND price_minor=200 AND status='pending_payment' FROM user_subscriptions WHERE id=s);
 BEGIN PERFORM financial_bind(q,u,ARRAY[s],'SAVE'); ASSERT false; EXCEPTION WHEN unique_violation THEN NULL; END;
 INSERT INTO card_transfer_receipts(user_id,subscription_id,filename,content_type,receipt_bytes,discount_minor,payable_minor,payment_card_id)
 VALUES(u,s,'test.pdf','application/pdf','receipt',50,170,card) RETURNING id INTO receipt;
 BEGIN UPDATE card_transfer_receipts SET payable_minor=1 WHERE id=receipt; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 BEGIN INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at)
 VALUES(u,s,'card_to_card',170,'USD','succeeded','wrong',now()); ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 INSERT INTO payments(user_id,subscription_id,method,amount_minor,currency,status,idempotency_key,completed_at)
 VALUES(u,s,'card_to_card',170,'EUR','succeeded','right',now()) RETURNING id INTO pay;
 UPDATE card_transfer_receipts SET status='approved',reviewed_at=now() WHERE id=receipt;
 BEGIN UPDATE card_transfer_receipts SET status='rejected' WHERE id=receipt; ASSERT false; EXCEPTION WHEN raise_exception THEN NULL; END;
 ASSERT (SELECT sales_before_refunds=150 AND tax_minor=15 AND customer_fee=5 FROM financial_report WHERE id=(SELECT attempt_id FROM financial_capture WHERE payment_id=pay));
END $$;
ROLLBACK;
