ALTER TABLE discount_codes ADD COLUMN assigned_user_id UUID REFERENCES users(id);
CREATE INDEX idx_discount_codes_assigned_user ON discount_codes(assigned_user_id) WHERE assigned_user_id IS NOT NULL;
