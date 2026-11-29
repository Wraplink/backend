DELETE FROM admin_section_permissions WHERE permission = 'authentication';
DELETE FROM admin_permission_events WHERE permission = 'authentication';

ALTER TABLE admin_section_permissions
    DROP CONSTRAINT admin_section_permissions_permission_check,
    ADD CONSTRAINT admin_section_permissions_permission_check CHECK (permission IN (
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies'
));

ALTER TABLE admin_permission_events
    DROP CONSTRAINT admin_permission_events_permission_check,
    ADD CONSTRAINT admin_permission_events_permission_check CHECK (permission IN (
    'payment_review', 'discount_admin',
    'users', 'orders', 'payment_methods', 'plans', 'starter_plans',
    'support', 'contact_messages', 'network_monitor', 'network_manage', 'domain_policies'
));
