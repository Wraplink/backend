BEGIN;
DO $$ BEGIN IF EXISTS(SELECT FROM financial_settlement) THEN RAISE EXCEPTION 'retain settlement history'; END IF; END $$;
DROP TRIGGER preserve_paid ON payments;
DROP TRIGGER preserve_priced_order ON user_subscriptions;
DROP TRIGGER refund_log ON financial_refund;
DROP FUNCTION financial_protect_paid();
CREATE OR REPLACE VIEW financial_report AS
 SELECT a.id,p.completed_at,p.status,a.method,a.currency,a.total_minor,a.tax_minor,a.customer_fee,a.merchant_fee,
 a.total_minor-a.tax_minor-a.customer_fee sales_before_refunds,
 c.provider_fee_minor,c.conversion_fee_minor,c.settlement_currency,c.settlement_minor,
 a.base_code,a.base_minor,coalesce(r.refunded,0) refund_minor
 FROM financial_attempt a JOIN financial_capture c ON c.attempt_id=a.id JOIN payments p ON p.id=c.payment_id
 LEFT JOIN LATERAL (SELECT sum(amount_minor) refunded FROM financial_refund WHERE attempt_id=a.id) r ON true;
DROP TABLE financial_settlement;
COMMIT;
