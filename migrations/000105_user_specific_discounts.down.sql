DROP INDEX IF EXISTS idx_discount_codes_assigned_user;
ALTER TABLE discount_codes DROP COLUMN IF EXISTS assigned_user_id;
