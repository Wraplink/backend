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

CREATE TABLE financial_method (
 method text REFERENCES payment_method_settings,
 currency text REFERENCES financial_currency,
 gateway_code text NOT NULL CHECK(btrim(gateway_code)<>''),
 gateway_decimals smallint NOT NULL CHECK(gateway_decimals BETWEEN 0 AND 9),
 unit_divisor integer NOT NULL DEFAULT 1 CHECK(unit_divisor=1 OR (currency='IRR' AND unit_divisor=10)),
 min_units bigint NOT NULL DEFAULT 1 CHECK(min_units>=0),
 max_units bigint NOT NULL DEFAULT 9223372036854775807 CHECK(max_units>=min_units),
 PRIMARY KEY(method,currency)
);
CREATE TABLE financial_source (
 base text REFERENCES financial_currency,
 currency text REFERENCES financial_currency,
 provider text NOT NULL CHECK(provider ~ '^[a-zA-Z0-9_-]{1,64}$'),
 refresh_seconds integer NOT NULL CHECK(refresh_seconds>=60),
 max_age_seconds integer NOT NULL CHECK(max_age_seconds>=refresh_seconds),
 PRIMARY KEY(base,currency), CHECK(base<>currency)
);
CREATE TABLE financial_rate (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 base text NOT NULL REFERENCES financial_currency,
 currency text NOT NULL REFERENCES financial_currency,
 source text NOT NULL CHECK(btrim(source)<>''),
 rate numeric(38,18) NOT NULL CHECK(rate>0 AND rate<'Infinity'::numeric),
 observed_at timestamptz NOT NULL CHECK(isfinite(observed_at) AND observed_at<=clock_timestamp()),
 CHECK(base<>currency), UNIQUE(base,currency,source,observed_at)
);
CREATE TRIGGER preserve_rates BEFORE UPDATE OR DELETE ON financial_rate FOR EACH ROW EXECUTE FUNCTION financial_immutable();
CREATE TABLE financial_price (
 plan_id uuid REFERENCES plans,
 currency text REFERENCES financial_currency,
 price_minor bigint NOT NULL CHECK(price_minor>=0),
 PRIMARY KEY(plan_id,currency)
);
CREATE TRIGGER method_log AFTER INSERT OR UPDATE OR DELETE ON financial_method FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER source_log AFTER INSERT OR UPDATE OR DELETE ON financial_source FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER rate_log AFTER INSERT ON financial_rate FOR EACH ROW EXECUTE FUNCTION financial_log();
CREATE TRIGGER price_log AFTER INSERT OR UPDATE OR DELETE ON financial_price FOR EACH ROW EXECUTE FUNCTION financial_log();

CREATE VIEW financial_plan_prices AS
SELECT p.id plan_id,c.code currency,x.amount_minor,m.method,
 CASE WHEN f.price_minor IS NULL THEN r.id END rate_id,
 CASE WHEN f.price_minor IS NULL THEN r.observed_at + make_interval(secs=>s.max_age_seconds) END expires_at
FROM plans p JOIN financial_currency b ON b.code=p.currency AND b.enabled
JOIN financial_settings flags ON flags.multicurrency
JOIN financial_currency c ON c.enabled
JOIN financial_method m ON m.currency=c.code
JOIN payment_method_settings pm ON pm.method=m.method AND pm.enabled
LEFT JOIN financial_price f ON f.plan_id=p.id AND f.currency=c.code
LEFT JOIN financial_source s ON s.base=b.code AND s.currency=c.code
LEFT JOIN LATERAL (
 SELECT * FROM financial_rate h WHERE h.base=s.base AND h.currency=s.currency AND h.source=s.provider
 AND h.observed_at<=statement_timestamp()
 AND h.observed_at>statement_timestamp()-make_interval(secs=>s.max_age_seconds)
 ORDER BY h.observed_at DESC LIMIT 1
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
COMMIT;
