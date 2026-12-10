ALTER TABLE network_saved_ips
    ADD COLUMN name text NOT NULL DEFAULT '' CHECK (char_length(name) <= 50),
    ADD COLUMN description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 200);
