CREATE TABLE mail_domains (
 name text PRIMARY KEY CHECK (name = lower(name) AND name ~ '^[a-z0-9][a-z0-9.-]+[.][a-z]{2,}$'),
 enabled boolean NOT NULL DEFAULT true
);
CREATE TABLE mail_accounts (
 id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
 address text UNIQUE NOT NULL CHECK (address=lower(address) AND address ~ '^[a-z0-9][a-z0-9._+-]*@[^@]+$'),
 domain text GENERATED ALWAYS AS (split_part(address,'@',2)) STORED REFERENCES mail_domains(name),
 display_name text NOT NULL, signature text NOT NULL DEFAULT '',
 enabled boolean NOT NULL DEFAULT true, quota_bytes bigint NOT NULL CHECK(quota_bytes>0),
 forward_to text REFERENCES mail_accounts(address) CHECK(forward_to<>address),
 password_hash text NOT NULL, secret bytea NOT NULL,
 deleted_at timestamptz
);
CREATE TABLE mail_aliases (
 address text PRIMARY KEY CHECK(address=lower(address)),
 domain text GENERATED ALWAYS AS (split_part(address,'@',2)) STORED REFERENCES mail_domains(name),
 account_id uuid NOT NULL REFERENCES mail_accounts(id) ON DELETE CASCADE
);
CREATE TABLE mail_grants (
 user_id uuid REFERENCES users(id) ON DELETE CASCADE,
 account_id uuid REFERENCES mail_accounts(id) ON DELETE CASCADE,
 can_send boolean NOT NULL DEFAULT false,
 PRIMARY KEY(user_id, account_id)
);
CREATE TABLE mail_sends (
 actor uuid NOT NULL, request_id uuid NOT NULL, account_id uuid NOT NULL REFERENCES mail_accounts(id),
 created_at timestamptz NOT NULL DEFAULT now(), status text NOT NULL DEFAULT 'pending',
 PRIMARY KEY(actor,request_id)
);
CREATE TABLE mail_audit (
 id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
 actor uuid NOT NULL, account_id uuid, action text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE VIEW mail_directory AS SELECT id,address,password_hash,quota_bytes FROM mail_accounts a
JOIN mail_domains d ON a.domain=d.name WHERE a.enabled AND d.enabled AND deleted_at IS NULL;
CREATE VIEW mail_routes AS
SELECT d.address,concat_ws(',',d.address,t.address) AS destination FROM mail_directory d
JOIN mail_accounts a ON a.id=d.id LEFT JOIN mail_directory t ON t.address=a.forward_to
UNION ALL
SELECT x.address,a.address FROM mail_aliases x JOIN mail_directory a ON a.id=x.account_id
JOIN mail_domains d ON d.name=x.domain WHERE d.enabled;
ALTER TABLE admin_section_permissions
    DROP CONSTRAINT admin_section_permissions_permission_check,
    ADD CONSTRAINT admin_section_permissions_permission_check CHECK (permission IN (
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications', 'mail_center', 'mail_manage', 'mail_delete'
));

ALTER TABLE admin_permission_events
    DROP CONSTRAINT admin_permission_events_permission_check,
    ADD CONSTRAINT admin_permission_events_permission_check CHECK (permission IN (
    'payment_review', 'discount_admin',
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications', 'mail_center', 'mail_manage', 'mail_delete'
));
