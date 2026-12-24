BEGIN;
DO $$ BEGIN
 IF EXISTS(SELECT FROM financial_audit) THEN RAISE EXCEPTION 'retain audited financial configuration'; END IF;
END $$;
DROP TABLE financial_settings,financial_currency,financial_audit;
DROP FUNCTION financial_log(),financial_immutable(),financial_round(numeric,numeric,bigint);
COMMIT;
