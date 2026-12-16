DROP VIEW mail_routes,mail_directory;
DROP TABLE mail_audit,mail_sends,mail_grants,mail_aliases,mail_accounts,mail_domains;
DELETE FROM admin_section_permissions WHERE permission IN ('mail_center','mail_manage','mail_delete');
DELETE FROM admin_permission_events WHERE permission IN ('mail_center','mail_manage','mail_delete');
ALTER TABLE admin_section_permissions
    DROP CONSTRAINT admin_section_permissions_permission_check,
    ADD CONSTRAINT admin_section_permissions_permission_check CHECK (permission IN (
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications'
));

ALTER TABLE admin_permission_events
    DROP CONSTRAINT admin_permission_events_permission_check,
    ADD CONSTRAINT admin_permission_events_permission_check CHECK (permission IN (
    'payment_review', 'discount_admin',
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication', 'email_notifications'
));
