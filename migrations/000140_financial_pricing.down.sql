BEGIN;
DO $$ BEGIN
 IF EXISTS(SELECT FROM financial_rate) OR EXISTS(SELECT FROM financial_price) OR EXISTS(SELECT FROM financial_method) OR EXISTS(SELECT FROM financial_source) THEN RAISE EXCEPTION 'retain finance pricing data'; END IF;
END $$;
DROP VIEW financial_plan_prices;
DROP TABLE financial_price,financial_rate,financial_source,financial_method;
COMMIT;
