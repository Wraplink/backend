BEGIN;
DO $$ BEGIN
 IF EXISTS(SELECT FROM financial_attempt) THEN RAISE EXCEPTION 'retain payment history'; END IF;
END $$;
DROP VIEW financial_report;
DROP TABLE financial_refund,financial_capture,financial_attempt;
DROP FUNCTION financial_match(),financial_refund_limit();
COMMIT;
