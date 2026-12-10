ALTER TABLE proxy_usage_reservations DROP CONSTRAINT usage_reconciliation_has_evidence,
    DROP COLUMN reconciliation_evidence, DROP COLUMN reconciled_by;
