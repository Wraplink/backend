CREATE TABLE admin_operation_reads (
 user_id uuid REFERENCES users(id) ON DELETE CASCADE,
 category text NOT NULL,
 version text NOT NULL,
 read_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY(user_id,category)
);
CREATE INDEX operations_revenue ON payments(completed_at) WHERE status='succeeded' AND subscription_id IS NOT NULL;
CREATE INDEX operations_orders ON user_subscriptions(created_at);
CREATE INDEX operations_activations ON user_subscriptions(activated_at);
CREATE INDEX operations_users ON users(created_at);
CREATE INDEX operations_failed ON payments(updated_at) WHERE status='failed';
CREATE INDEX operations_recent_payments ON payments((coalesce(completed_at,updated_at))) WHERE status IN ('failed','succeeded') AND subscription_id IS NOT NULL;
CREATE INDEX operations_contacts ON contact_messages(created_at);
CREATE INDEX operations_tickets ON support_tickets(created_at);
