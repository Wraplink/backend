BEGIN;
DO $$ BEGIN
 IF EXISTS(SELECT FROM financial_tax) OR EXISTS(SELECT FROM financial_fee) THEN RAISE EXCEPTION 'retain finance rules'; END IF;
END $$;
DROP FUNCTION financial_calculate(bigint,text,text,text,boolean);
DROP TABLE financial_tax,financial_fee;
COMMIT;
