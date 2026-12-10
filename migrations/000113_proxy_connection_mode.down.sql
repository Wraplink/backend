UPDATE user_connection_modes SET mode='gaming' WHERE mode='proxy';
DELETE FROM network_domain_policies WHERE connection_modes=ARRAY['proxy']::text[];
UPDATE network_domain_policies SET connection_modes=array_remove(connection_modes,'proxy') WHERE 'proxy'=ANY(connection_modes);
ALTER TABLE user_connection_modes DROP CONSTRAINT user_connection_modes_mode_check;
ALTER TABLE user_connection_modes ADD CONSTRAINT user_connection_modes_mode_check CHECK (mode IN ('gaming','developer'));
