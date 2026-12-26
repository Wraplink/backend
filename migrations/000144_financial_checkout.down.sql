BEGIN;
DO $$ BEGIN
 IF EXISTS(SELECT FROM financial_quote) OR EXISTS(SELECT FROM financial_tax_profile) OR EXISTS(SELECT FROM financial_rate WHERE effective_at IS NOT NULL) OR EXISTS(SELECT FROM financial_method WHERE NOT enabled) OR EXISTS(SELECT FROM financial_price WHERE NOT enabled) THEN RAISE EXCEPTION 'retain checkout data'; END IF;
END $$;
DROP TRIGGER capture_card ON payments;
DROP FUNCTION financial_capture_card(),financial_bind(uuid,uuid,uuid[],text),financial_share(text,numeric,numeric,numeric);
ALTER TABLE financial_attempt DROP COLUMN quote_id;
DROP TABLE financial_submission,financial_quote,financial_tax_profile;
CREATE OR REPLACE VIEW financial_plan_prices AS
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
 SELECT h.id,h.rate,h.observed_at FROM financial_rate h WHERE h.base=s.base AND h.currency=s.currency AND h.source=s.provider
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

ALTER TABLE financial_rate DROP COLUMN effective_at;
ALTER TABLE financial_method DROP COLUMN enabled;
ALTER TABLE financial_price DROP COLUMN enabled;
COMMIT;
