ALTER TABLE network_domain_policy_revision
 ADD COLUMN gaming_dns_strategy text NOT NULL DEFAULT 'selective'
 CHECK (gaming_dns_strategy IN ('selective','hijack_all'));
