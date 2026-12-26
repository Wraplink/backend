BEGIN;
CREATE TABLE financial_tax (
 version bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 jurisdiction text CHECK(btrim(jurisdiction)<>''),
 name text NOT NULL CHECK(btrim(name)<>''),
 enabled boolean NOT NULL DEFAULT false,
 bps integer NOT NULL CHECK(bps BETWEEN 0 AND 10000),
 inclusive boolean NOT NULL,
 tax_fee boolean NOT NULL,
 validity tstzrange NOT NULL DEFAULT '(,)' CHECK(NOT isempty(validity))
);
CREATE TABLE financial_fee (
 version bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 currency text REFERENCES financial_currency,
 method text REFERENCES payment_method_settings,
 enabled boolean NOT NULL DEFAULT false,
 fixed_minor bigint NOT NULL DEFAULT 0 CHECK(fixed_minor>=0),
 bps integer NOT NULL DEFAULT 0 CHECK(bps BETWEEN 0 AND 10000),
 minimum_minor bigint NOT NULL DEFAULT 0 CHECK(minimum_minor>=0),
 maximum_minor bigint CHECK(maximum_minor>=minimum_minor),
 basis text NOT NULL CHECK(basis IN ('order','net','gross')),
 payer text NOT NULL CHECK(payer IN ('merchant','customer')),
 validity tstzrange NOT NULL DEFAULT '(,)' CHECK(NOT isempty(validity)),
 CHECK(currency IS NOT NULL OR (fixed_minor=0 AND minimum_minor=0 AND maximum_minor IS NULL))
);
CREATE TRIGGER tax_log AFTER INSERT ON financial_tax FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER fee_log AFTER INSERT ON financial_fee FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER preserve_tax BEFORE UPDATE OR DELETE ON financial_tax FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TRIGGER preserve_fee BEFORE UPDATE OR DELETE ON financial_fee FOR EACH ROW EXECUTE FUNCTION financial_immutable();

CREATE FUNCTION financial_calculate(order_minor bigint,code_in text,method_in text,region text,exempt boolean)
RETURNS TABLE(currency text,amount_minor bigint,taxable_minor bigint,tax_bps integer,tax_minor bigint,
 customer_fee bigint,merchant_fee bigint,total_minor bigint,tax_version bigint,fee_version bigint)
LANGUAGE plpgsql STABLE AS $$
DECLARE
 cfg financial_settings;
 c financial_currency;
 t financial_tax;
 f financial_fee;
 net bigint;
 gross bigint;
 fee bigint;
 units numeric;
 m financial_method;
BEGIN
 IF order_minor IS NULL OR order_minor<0 OR exempt IS NULL THEN RAISE EXCEPTION 'invalid order'; END IF;
 SELECT * INTO STRICT cfg FROM financial_settings;
 SELECT * INTO STRICT c FROM financial_currency WHERE code=code_in AND enabled AND (cfg.multicurrency OR is_default);
 SELECT fm.* INTO STRICT m FROM financial_method fm JOIN payment_method_settings pm USING(method)
 WHERE fm.method=method_in AND fm.currency=code_in AND pm.enabled;
 SELECT * INTO t FROM financial_tax WHERE cfg.tax_enabled AND (jurisdiction IS NULL OR jurisdiction=region)
 AND validity @> statement_timestamp() ORDER BY jurisdiction IS NOT NULL DESC,version DESC LIMIT 1;
 SELECT a.* INTO f FROM financial_fee a WHERE cfg.fees_enabled AND (a.currency IS NULL OR a.currency=code_in)
 AND (a.method IS NULL OR a.method=method_in) AND validity @> statement_timestamp()
 ORDER BY a.method IS NOT NULL DESC,a.currency IS NOT NULL DESC,a.version DESC LIMIT 1;
 currency:=code_in; amount_minor:=order_minor; tax_version:=t.version; fee_version:=f.version;
 tax_bps:=CASE WHEN t.enabled AND NOT exempt THEN t.bps ELSE 0 END;
 tax_minor:=financial_round(order_minor::numeric*tax_bps,CASE WHEN t.inclusive THEN 10000+tax_bps ELSE 10000 END,1);
 net:=order_minor-CASE WHEN t.inclusive THEN tax_minor ELSE 0 END;
 gross:=net+tax_minor;
 customer_fee:=0; merchant_fee:=0;
 IF f.enabled AND order_minor>0 THEN
  fee:=least(f.maximum_minor::numeric,greatest(f.minimum_minor::numeric,f.fixed_minor::numeric+
   financial_round((CASE f.basis WHEN 'net' THEN net WHEN 'gross' THEN gross ELSE order_minor END)::numeric*f.bps,10000,1)))::bigint;
  IF f.payer='merchant' THEN merchant_fee:=fee; ELSE customer_fee:=fee; END IF;
 END IF;
 taxable_minor:=CASE WHEN tax_bps>0 THEN net ELSE 0 END;
 IF t.tax_fee AND tax_bps>0 THEN
  taxable_minor:=taxable_minor+customer_fee;
  tax_minor:=tax_minor+financial_round(customer_fee::numeric*tax_bps,10000,1);
 END IF;
 total_minor:=financial_round(net::numeric+tax_minor+customer_fee,1,c.increment_minor);
 units:=total_minor*power(10::numeric,m.gateway_decimals);
 IF (order_minor>0 AND total_minor=0) OR mod(units,m.unit_divisor*power(10::numeric,c.decimals))<>0
 OR div(units,m.unit_divisor*power(10::numeric,c.decimals)) NOT BETWEEN m.min_units AND m.max_units THEN
  RAISE EXCEPTION 'unrepresentable or out of bounds payment';
 END IF;
 RETURN NEXT;
END $$;
COMMIT;
