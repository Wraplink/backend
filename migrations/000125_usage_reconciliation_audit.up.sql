ALTER TABLE proxy_usage_reservations
    ADD COLUMN reconciled_by uuid REFERENCES users(id) ON DELETE RESTRICT,
    ADD COLUMN reconciliation_evidence text,
    ADD CONSTRAINT usage_reconciliation_has_evidence CHECK (
        (reconciled_by IS NULL AND reconciliation_evidence IS NULL)
        OR (reconciled_by IS NOT NULL AND settled_at IS NOT NULL AND reconciliation_evidence IS NOT NULL
            AND length(btrim(reconciliation_evidence)) BETWEEN 1 AND 1000)
    );
