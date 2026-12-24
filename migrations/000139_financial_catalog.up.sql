BEGIN;
CREATE TABLE financial_currency (
 code text PRIMARY KEY CHECK(code ~ '^[A-Z]{3}$'),
 name_en text NOT NULL CHECK(btrim(name_en)<>''),
 name_fa text NOT NULL CHECK(btrim(name_fa)<>''),
 symbol text NOT NULL CHECK(btrim(symbol)<>''),
 iso_code text UNIQUE NOT NULL CHECK(iso_code ~ '^[A-Z]{3}$'),
 decimals smallint NOT NULL CHECK(decimals BETWEEN 0 AND 9),
 increment_minor bigint NOT NULL DEFAULT 1 CHECK(increment_minor>0),
 display_format text NOT NULL DEFAULT 'symbol' CHECK(display_format IN ('symbol','code','name','toman')),
 enabled boolean NOT NULL DEFAULT false,
 is_default boolean NOT NULL DEFAULT false,
 is_base boolean NOT NULL DEFAULT false,
 sort_order integer NOT NULL,
 CHECK(enabled OR NOT (is_default OR is_base)),
 CHECK(display_format <> 'toman' OR code='IRR'),
 CHECK(code <> 'IRR' OR (decimals=0 AND iso_code='IRR'))
);
CREATE UNIQUE INDEX financial_one_default ON financial_currency(is_default) WHERE is_default;
CREATE UNIQUE INDEX financial_one_base ON financial_currency(is_base) WHERE is_base;
INSERT INTO financial_currency(code,name_en,name_fa,symbol,iso_code,decimals,sort_order) VALUES
 ('IRR','Iranian rial','ریال ایران','﷼','IRR',0,1),
 ('USD','US dollar','دلار آمریکا','$','USD',2,2),
 ('EUR','Euro','یورو','€','EUR',2,3),
 ('CAD','Canadian dollar','دلار کانادا','CA$','CAD',2,4),
 ('AED','UAE dirham','درهم امارات','د.إ','AED',2,5),
 ('TRY','Turkish lira','لیر ترکیه','₺','TRY',2,6),
 ('GBP','British pound','پوند بریتانیا','£','GBP',2,7);
CREATE TABLE financial_settings (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 multicurrency boolean NOT NULL DEFAULT false,
 tax_enabled boolean NOT NULL DEFAULT false,
 fees_enabled boolean NOT NULL DEFAULT false
);
INSERT INTO financial_settings DEFAULT VALUES;
CREATE TABLE financial_audit (
 version bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 changed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
 actor text NOT NULL, entity text NOT NULL, previous_value jsonb, new_value jsonb
);
CREATE FUNCTION financial_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 RAISE EXCEPTION 'immutable financial record';
END $$;
CREATE TRIGGER immutable_audit BEFORE UPDATE OR DELETE ON financial_audit
 FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE FUNCTION financial_log() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO financial_audit(actor,entity,previous_value,new_value)
 VALUES(coalesce(nullif(current_setting('wraplink.actor',true),''),session_user),TG_TABLE_NAME,to_jsonb(OLD),to_jsonb(NEW));
 RETURN NULL;
END $$;
CREATE TRIGGER currency_log AFTER INSERT OR UPDATE ON financial_currency FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER settings_log AFTER UPDATE ON financial_settings FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER preserve_currency BEFORE DELETE OR UPDATE OF code,iso_code,decimals ON financial_currency FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TRIGGER preserve_settings BEFORE DELETE ON financial_settings FOR EACH ROW EXECUTE FUNCTION financial_immutable();

-- Half up at the target increment, with no intermediate division rounding.
CREATE FUNCTION financial_round(n numeric,d numeric,step_minor bigint) RETURNS bigint
LANGUAGE plpgsql IMMUTABLE STRICT AS $$
BEGIN
 IF n<0 OR d<=0 OR step_minor<=0 OR n>='Infinity'::numeric OR d>='Infinity'::numeric THEN
  RAISE EXCEPTION 'invalid financial operands';
 END IF;
 RETURN (div(2*n+d*step_minor,2*d*step_minor)*step_minor)::bigint;
END $$;
COMMIT;
