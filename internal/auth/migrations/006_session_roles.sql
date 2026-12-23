ALTER TABLE auth_session ADD COLUMN roles text[] NOT NULL DEFAULT '{}';
