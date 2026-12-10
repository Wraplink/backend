ALTER TABLE user_connection_modes DROP CONSTRAINT user_connection_modes_mode_check;
ALTER TABLE user_connection_modes ADD CONSTRAINT user_connection_modes_mode_check CHECK (mode IN ('gaming','developer','proxy'));
