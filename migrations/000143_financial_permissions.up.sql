BEGIN;
ALTER TABLE admin_section_permissions
    DROP CONSTRAINT IF EXISTS admin_section_permissions_permission_check,
    ADD CONSTRAINT admin_section_permissions_permission_check CHECK (permission IN (
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications', 'mail_center', 'mail_manage', 'mail_delete',
    'receipts_view', 'receipts_decide', 'wallet_decide', 'discounts_view', 'discounts_create', 'discounts_disable', 'discounts_email', 'domains_view','domains_save','domains_delete','dashboard_view', 'plans_view', 'plans_save', 'plans_retire', 'starter_view', 'starter_create', 'starter_update', 'tickets_view', 'tickets_reply', 'tickets_status', 'contacts_view', 'contacts_update', 'auth_view', 'auth_update', 'sessions_disconnect', 'dns_clear', 'nodes_delete', 'ip_release', 'lifecycle_manage', 'usage_reconcile', 'proxy_update', 'proxy_revoke', 'sessions_view', 'dns_view', 'proxy_view', 'protection_view', 'protection_manage', 'blocked_manage', 'currencies_view', 'currencies_manage', 'rates_manage', 'tax_manage', 'fees_manage', 'financial_reports_view', 'methods_view', 'methods_update', 'cards_create', 'cards_update', 'email_view', 'email_settings', 'email_test', 'email_publish', 'email_message'
));

ALTER TABLE admin_permission_events
    DROP CONSTRAINT IF EXISTS admin_permission_events_permission_check,
    ADD CONSTRAINT admin_permission_events_permission_check CHECK (permission IN (
    'payment_review', 'discount_admin',
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications', 'mail_center', 'mail_manage', 'mail_delete',
    'receipts_view', 'receipts_decide', 'wallet_decide', 'discounts_view', 'discounts_create', 'discounts_disable', 'discounts_email', 'domains_view','domains_save','domains_delete','dashboard_view', 'plans_view', 'plans_save', 'plans_retire', 'starter_view', 'starter_create', 'starter_update', 'tickets_view', 'tickets_reply', 'tickets_status', 'contacts_view', 'contacts_update', 'auth_view', 'auth_update', 'sessions_disconnect', 'dns_clear', 'nodes_delete', 'ip_release', 'lifecycle_manage', 'usage_reconcile', 'proxy_update', 'proxy_revoke', 'sessions_view', 'dns_view', 'proxy_view', 'protection_view', 'protection_manage', 'blocked_manage', 'currencies_view', 'currencies_manage', 'rates_manage', 'tax_manage', 'fees_manage', 'financial_reports_view', 'methods_view', 'methods_update', 'cards_create', 'cards_update', 'email_view', 'email_settings', 'email_test', 'email_publish', 'email_message'
));

COMMIT;
