BEGIN;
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
