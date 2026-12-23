CREATE TABLE person_request (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    kind text NOT NULL CHECK (kind IN ('export', 'erasure')),
    actor text NOT NULL,
    actor_subject text NOT NULL CHECK (actor_subject <> ''),
    actor_issuer text NOT NULL,
    reason text NOT NULL CHECK (reason <> ''),
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'done', 'failed')),
    done_at timestamptz,
    CHECK ((state = 'open') = (done_at IS NULL))
);

CREATE INDEX person_request_created ON person_request (kind, created_at DESC, id DESC);
