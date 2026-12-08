ALTER TABLE user_connection_modes DROP CONSTRAINT user_connection_modes_mode_check;
UPDATE user_connection_modes SET mode = CASE mode WHEN 'smart' THEN 'gaming' WHEN 'streaming' THEN 'developer' ELSE mode END;
ALTER TABLE user_connection_modes ALTER COLUMN mode SET DEFAULT 'gaming';
ALTER TABLE user_connection_modes ADD CONSTRAINT user_connection_modes_mode_check CHECK (mode IN ('gaming', 'developer'));

UPDATE network_domain_policies p
SET connection_modes = ARRAY(SELECT DISTINCT CASE m WHEN 'smart' THEN 'gaming' WHEN 'streaming' THEN 'developer' ELSE m END FROM unnest(p.connection_modes) AS t(m) ORDER BY 1)
WHERE connection_modes && ARRAY['smart','streaming']::text[];
