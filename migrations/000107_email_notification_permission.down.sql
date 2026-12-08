DELETE FROM admin_section_permissions WHERE permission='email_notifications';
ALTER TABLE admin_section_permissions
    DROP CONSTRAINT admin_section_permissions_permission_check,
    ADD CONSTRAINT admin_section_permissions_permission_check CHECK (permission IN (
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies', 'authentication'
));

-- Retain the expanded audit constraint and historical permission events.
-- Older application versions cannot grant the removed section permission.
