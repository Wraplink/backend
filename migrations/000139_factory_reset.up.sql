CREATE TABLE IF NOT EXISTS factory_reset_audit (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_id uuid NOT NULL,
    scope text NOT NULL CHECK (scope IN ('network', 'payment_methods', 'email_marketing', 'all')),
    settings_before jsonb NOT NULL,
    settings_after jsonb NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
