BEGIN;
DO $$ BEGIN IF EXISTS(SELECT FROM financial_preference) THEN RAISE EXCEPTION 'retain currency preferences'; END IF; END $$;
DROP TABLE financial_preference;
COMMIT;
