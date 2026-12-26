BEGIN;
LOCK TABLE financial_preference IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN IF EXISTS(SELECT FROM financial_preference) THEN RAISE EXCEPTION 'retain currency preferences'; END IF; END $$;
DROP TABLE financial_preference;
COMMIT;
