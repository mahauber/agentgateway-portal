CREATE TABLE auth_session (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    subject text NOT NULL,
    name text NOT NULL,
    admin boolean NOT NULL,
    id_token text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);

CREATE INDEX auth_session_expires ON auth_session (expires_at);
