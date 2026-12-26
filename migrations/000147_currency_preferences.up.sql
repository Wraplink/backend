BEGIN;
CREATE TABLE financial_preference (
 user_id uuid PRIMARY KEY REFERENCES users ON DELETE CASCADE,
 currency text NOT NULL REFERENCES financial_currency,
 updated_at timestamptz NOT NULL DEFAULT now()
);
COMMIT;
