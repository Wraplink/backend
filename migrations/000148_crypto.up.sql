BEGIN;
CREATE TYPE crypto_state AS ENUM ('Pending','Detected','Confirming','Confirmed','Completed','Underpaid','Overpaid','Expired','Failed','Manual Review','Refunded');
CREATE TABLE crypto_settings (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 policy jsonb NOT NULL
);
INSERT INTO crypto_settings(policy) VALUES ('{"Enabled":false,"Method":"USDT-TRON","Currency":"USD","Min":"100","Max":"100000","Minutes":15,"Confirmations":30,"PollSeconds":60,"RateSource":"BTCPay"}');
CREATE TABLE crypto_invoices (
 id uuid PRIMARY KEY, subscription_id uuid NOT NULL REFERENCES user_subscriptions(id),
 user_id uuid NOT NULL REFERENCES users(id), policy jsonb NOT NULL,
 quote_id uuid UNIQUE NOT NULL REFERENCES financial_quote, total bigint NOT NULL CHECK(total>0), tax bigint NOT NULL, inclusive boolean NOT NULL,
 price bigint NOT NULL CHECK(price>0), fee bigint NOT NULL CHECK(fee>=0),
 discount bigint NOT NULL DEFAULT 0, discount_id uuid REFERENCES discount_codes(id),
 gateway_id text UNIQUE, address text, due numeric(38,6), rate numeric(60,30),
 expires_at timestamptz, created_at timestamptz NOT NULL DEFAULT now(),
 state crypto_state NOT NULL DEFAULT 'Pending', next_poll timestamptz DEFAULT now(),
 paid numeric(38,6) DEFAULT 0, confirmations int DEFAULT 0,
 settled_at timestamptz, revision bigint DEFAULT 0 NOT NULL
);
CREATE UNIQUE INDEX crypto_one_live ON crypto_invoices(subscription_id) WHERE state NOT IN ('Expired','Failed','Manual Review');
CREATE INDEX crypto_poll ON crypto_invoices(next_poll);
CREATE TABLE crypto_transfers (
 network text NOT NULL, txid text NOT NULL, invoice_id uuid NOT NULL REFERENCES crypto_invoices,
 PRIMARY KEY(network,txid)
);
CREATE TABLE crypto_deliveries (delivery text PRIMARY KEY, received_at timestamptz NOT NULL DEFAULT now());
CREATE TABLE crypto_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY, invoice_id uuid REFERENCES crypto_invoices,
 actor uuid, event text NOT NULL, occurred_at timestamptz NOT NULL DEFAULT now(), details jsonb
);
CREATE INDEX crypto_history ON crypto_audit(invoice_id,id);
UPDATE payment_method_settings SET enabled=false WHERE method='crypto';
-- Card and crypto checkout lock the same subscription before inserting.
CREATE FUNCTION reject_competing_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF EXISTS(SELECT FROM crypto_invoices WHERE subscription_id=NEW.subscription_id AND state NOT IN ('Expired','Failed')) THEN
  RAISE EXCEPTION 'Crypto invoice outstanding';
 END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER crypto_receipt_guard BEFORE INSERT ON card_transfer_receipts FOR EACH ROW EXECUTE FUNCTION reject_competing_receipt();
CREATE TRIGGER crypto_audit_immutable BEFORE UPDATE OR DELETE ON crypto_audit FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE FUNCTION crypto_refunded() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE invoice uuid;
BEGIN
 UPDATE crypto_invoices i SET state='Refunded',next_poll=NULL,revision=revision+1
 FROM financial_attempt a WHERE a.id=NEW.attempt_id AND a.method='crypto' AND a.quote_id=i.quote_id
 AND i.state IN ('Completed','Manual Review') AND i.settled_at IS NOT NULL
 AND (SELECT sum(amount_minor) FROM financial_refund WHERE attempt_id=a.id)=a.total_minor RETURNING i.id INTO invoice;
 IF FOUND THEN INSERT INTO crypto_audit(invoice_id,event) VALUES(invoice,'Refunded'); END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER crypto_refund AFTER INSERT ON financial_refund FOR EACH ROW EXECUTE FUNCTION crypto_refunded();

-- The initial provider binding is write-once. Polling only updates observations.
CREATE FUNCTION protect_crypto_quote() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF (OLD.id,OLD.subscription_id,OLD.user_id,OLD.policy,OLD.quote_id,OLD.total,OLD.tax,OLD.inclusive,OLD.price,OLD.fee,OLD.discount,OLD.discount_id,OLD.created_at)
 IS DISTINCT FROM (NEW.id,NEW.subscription_id,NEW.user_id,NEW.policy,NEW.quote_id,NEW.total,NEW.tax,NEW.inclusive,NEW.price,NEW.fee,NEW.discount,NEW.discount_id,NEW.created_at)
 OR (OLD.gateway_id IS NOT NULL AND (OLD.gateway_id,OLD.address,OLD.due,OLD.rate,OLD.expires_at)
 IS DISTINCT FROM (NEW.gateway_id,NEW.address,NEW.due,NEW.rate,NEW.expires_at))
 OR (OLD.settled_at IS NOT NULL AND OLD.settled_at IS DISTINCT FROM NEW.settled_at)
 THEN RAISE EXCEPTION 'immutable crypto quote or settlement'; END IF;
 RETURN NEW;
END $$;
CREATE TRIGGER crypto_quote_lock BEFORE UPDATE ON crypto_invoices FOR EACH ROW EXECUTE FUNCTION protect_crypto_quote();
ALTER TABLE crypto_invoices ADD CONSTRAINT crypto_provider_binding CHECK (
 num_nonnulls(gateway_id,address,due,rate,expires_at)=0 OR
 (num_nonnulls(gateway_id,address,due,rate,expires_at)=5 AND due>0 AND rate>0 AND expires_at>created_at));
CREATE INDEX crypto_transfers_invoice ON crypto_transfers(invoice_id);
COMMIT;
