ALTER TABLE user_connection_modes DROP CONSTRAINT user_connection_modes_mode_check;
UPDATE user_connection_modes SET mode = 'streaming' WHERE mode = 'developer';
ALTER TABLE user_connection_modes ALTER COLUMN mode SET DEFAULT 'smart';
ALTER TABLE user_connection_modes ADD CONSTRAINT user_connection_modes_mode_check CHECK (mode IN ('smart', 'gaming', 'streaming'));

UPDATE network_domain_policies p
SET connection_modes = ARRAY(SELECT DISTINCT CASE m WHEN 'developer' THEN 'streaming' ELSE m END FROM unnest(p.connection_modes) AS t(m) ORDER BY 1)
WHERE connection_modes @> ARRAY['developer']::text[];
-- Original smart preferences cannot be distinguished from gaming after migration.
