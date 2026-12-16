ALTER TABLE auth_session ADD COLUMN groups text[] NOT NULL DEFAULT '{}';
