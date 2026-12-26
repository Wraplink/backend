BEGIN;
LOCK TABLE crypto_invoices,crypto_audit,crypto_deliveries IN ACCESS EXCLUSIVE MODE;
DO $$ BEGIN
 IF EXISTS (SELECT FROM crypto_deliveries) OR EXISTS (SELECT FROM crypto_invoices) OR EXISTS (SELECT FROM crypto_audit) THEN
 RAISE EXCEPTION 'Preserve crypto audit and invoice records. Disable checkout instead.';
 END IF;
END $$;
DROP TRIGGER crypto_receipt_guard ON card_transfer_receipts;
DROP FUNCTION reject_competing_receipt();
DROP TRIGGER crypto_refund ON financial_refund;
DROP FUNCTION crypto_refunded();
UPDATE payment_method_settings SET enabled=false WHERE method='crypto';
DROP TABLE crypto_audit,crypto_deliveries,crypto_transfers,crypto_invoices,crypto_settings;
DROP TYPE crypto_state;
DROP FUNCTION protect_crypto_quote();
COMMIT;
