CREATE TABLE IF NOT EXISTS email_notification_global (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 enabled boolean NOT NULL DEFAULT true
);
INSERT INTO email_notification_global(singleton) VALUES(true) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS email_notification_settings (
 event_code text PRIMARY KEY,
 enabled boolean NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 updated_by uuid
);
CREATE TABLE IF NOT EXISTS email_notification_preferences (
 user_id uuid NOT NULL,
 event_code text NOT NULL,
 enabled boolean NOT NULL,
 PRIMARY KEY(user_id,event_code)
);
CREATE TABLE IF NOT EXISTS email_notification_settings_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 event_code text NOT NULL,
 enabled boolean NOT NULL,
 actor_id uuid NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS email_notification_outbox (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 user_id uuid NOT NULL,
 event_code text NOT NULL,
 dedupe_key text NOT NULL,
 payload jsonb NOT NULL DEFAULT '{}'::jsonb,
 status text NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','processing','sent','failed','suppressed')),
 attempts integer NOT NULL DEFAULT 0 CHECK(attempts >= 0),
 available_at timestamptz NOT NULL DEFAULT now(),
 lease_until timestamptz,
 created_at timestamptz NOT NULL DEFAULT now(),
 sent_at timestamptz,
 UNIQUE(user_id,event_code,dedupe_key)
);
CREATE INDEX IF NOT EXISTS email_notification_outbox_pending_idx ON email_notification_outbox(available_at,id) WHERE status='pending';
CREATE INDEX IF NOT EXISTS email_notification_outbox_lease_idx ON email_notification_outbox(lease_until) WHERE status='processing';
CREATE TABLE IF NOT EXISTS email_notification_delivery_attempts (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 outbox_id bigint NOT NULL REFERENCES email_notification_outbox(id) ON DELETE CASCADE,
 attempt integer NOT NULL,
 outcome text NOT NULL,
 error_code text,
 created_at timestamptz NOT NULL DEFAULT now(),
 UNIQUE(outbox_id,attempt)
);

CREATE TABLE IF NOT EXISTS email_notification_test_cooldown (user_id uuid PRIMARY KEY,last_requested_at timestamptz NOT NULL);

CREATE TABLE IF NOT EXISTS email_notification_activation_epoch (
 singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
 starts_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO email_notification_activation_epoch(singleton) VALUES(true) ON CONFLICT DO NOTHING;

-- Publication records are separate from individual delivery attempts.
CREATE TABLE IF NOT EXISTS email_notification_publications (
 id uuid PRIMARY KEY,
 actor_id uuid NOT NULL,
 event_code text NOT NULL CHECK(event_code IN ('SERVICE_ANNOUNCEMENT','NETWORK_MAINTENANCE_SCHEDULED','NETWORK_MAINTENANCE_COMPLETED','TERMS_UPDATED','PRIVACY_POLICY_UPDATED','SERVICE_FEATURE_AVAILABLE')),
 payload jsonb NOT NULL,
 audience text NOT NULL CHECK(audience IN ('selected','all')),
 status text NOT NULL DEFAULT 'draft' CHECK(status IN ('draft','queued','completed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 published_at timestamptz
);
CREATE TABLE IF NOT EXISTS email_notification_publication_recipients (
 publication_id uuid NOT NULL REFERENCES email_notification_publications(id) ON DELETE CASCADE,
 user_id uuid NOT NULL,
 PRIMARY KEY(publication_id,user_id)
);
CREATE INDEX IF NOT EXISTS email_notification_publications_created_idx ON email_notification_publications(created_at DESC,id);

CREATE INDEX IF NOT EXISTS email_notification_outbox_publication_idx ON email_notification_outbox(event_code,dedupe_key,status);

-- Browser recognition is informational and never grants authentication privileges.
CREATE TABLE IF NOT EXISTS email_notification_known_devices (
 user_id uuid NOT NULL,
 device_token_hash text NOT NULL,
 first_seen_at timestamptz NOT NULL DEFAULT now(),
 last_seen_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(user_id,device_token_hash)
);

CREATE INDEX IF NOT EXISTS email_notification_known_devices_last_seen_idx ON email_notification_known_devices(last_seen_at);

-- Extend the existing constraint for consent-gated promotional publications.
DO $migration$
BEGIN
 IF NOT EXISTS (
  SELECT 1 FROM pg_constraint
  WHERE conrelid='email_notification_publications'::regclass
    AND conname='email_notification_publications_event_code_check'
    AND pg_get_constraintdef(oid) LIKE '%PROMOTION_AVAILABLE%'
    AND pg_get_constraintdef(oid) LIKE '%SPECIAL_OFFER%'
 ) THEN
  LOCK TABLE email_notification_publications IN ACCESS EXCLUSIVE MODE;
  IF NOT EXISTS (
   SELECT 1 FROM pg_constraint
   WHERE conrelid='email_notification_publications'::regclass
     AND conname='email_notification_publications_event_code_check'
     AND pg_get_constraintdef(oid) LIKE '%PROMOTION_AVAILABLE%'
     AND pg_get_constraintdef(oid) LIKE '%SPECIAL_OFFER%'
  ) THEN
   ALTER TABLE email_notification_publications DROP CONSTRAINT IF EXISTS email_notification_publications_event_code_check;
   ALTER TABLE email_notification_publications ADD CONSTRAINT email_notification_publications_event_code_check CHECK(event_code IN ('SERVICE_ANNOUNCEMENT','NETWORK_MAINTENANCE_SCHEDULED','NETWORK_MAINTENANCE_COMPLETED','TERMS_UPDATED','PRIVACY_POLICY_UPDATED','SERVICE_FEATURE_AVAILABLE','PROMOTION_AVAILABLE','SPECIAL_OFFER'));
  END IF;
 END IF;
END
$migration$;

-- Persist observed SNI availability across scanner restarts and replicas.
CREATE TABLE IF NOT EXISTS email_notification_sni_availability (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 healthy boolean NOT NULL,
 incident_id uuid,
 observed_at timestamptz NOT NULL DEFAULT now(),
 CHECK(healthy = (incident_id IS NULL))
);

CREATE TABLE IF NOT EXISTS email_notification_marketing_settings (
 singleton boolean PRIMARY KEY DEFAULT true CHECK(singleton),
 inactivity_days integer NOT NULL DEFAULT 30 CHECK(inactivity_days BETWEEN 7 AND 365),
 purchase_days integer NOT NULL DEFAULT 7 CHECK(purchase_days BETWEEN 1 AND 365),
 cooldown_days integer NOT NULL DEFAULT 7 CHECK(cooldown_days BETWEEN 7 AND 365),
 updated_at timestamptz NOT NULL DEFAULT now(),
 updated_by uuid
);
INSERT INTO email_notification_marketing_settings(singleton) VALUES(true) ON CONFLICT DO NOTHING;
