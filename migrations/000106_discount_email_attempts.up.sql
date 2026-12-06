CREATE TABLE discount_email_attempts (
 id uuid PRIMARY KEY,
 discount_id uuid NOT NULL REFERENCES discount_codes(id),
 admin_id uuid NOT NULL REFERENCES users(id),
 attempted_at timestamptz NOT NULL DEFAULT now(),
 status text NOT NULL CHECK (status IN ('pending','sent','failed'))
);
CREATE INDEX discount_email_attempts_recent ON discount_email_attempts(discount_id,attempted_at DESC);
