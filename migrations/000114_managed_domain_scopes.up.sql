ALTER TABLE dns_managed_domains ADD COLUMN connection_modes text[] NOT NULL DEFAULT '{}';
ALTER TABLE dns_managed_domains ADD CONSTRAINT dns_managed_domain_scopes_check CHECK (connection_modes <@ ARRAY['gaming','developer','proxy']::text[] AND array_position(connection_modes,NULL) IS NULL);
