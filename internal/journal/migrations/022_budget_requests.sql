CREATE TABLE budget_request (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    gateway text NOT NULL,
    month text NOT NULL CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    requester text NOT NULL,
    requester_subject text NOT NULL CHECK (requester_subject <> ''),
    requester_issuer text NOT NULL DEFAULT '',
    target_kind text NOT NULL CHECK (target_kind IN ('budget', 'key')),
    descriptor text[] NOT NULL,
    budget_values text[] NOT NULL,
    units bigint NOT NULL CHECK (units > 0),
    reason text NOT NULL,
    state text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'granted', 'declined')),
    decided_at timestamptz,
    decider text NOT NULL DEFAULT '',
    decider_subject text NOT NULL DEFAULT '',
    decider_issuer text NOT NULL DEFAULT '',
    decision text NOT NULL DEFAULT '',
    CHECK ((state = 'open') = (decided_at IS NULL))
);

CREATE UNIQUE INDEX budget_request_open ON budget_request (gateway, month, target_kind, descriptor, budget_values)
    WHERE state = 'open';

CREATE INDEX budget_request_month ON budget_request (gateway, month, created_at DESC, id DESC);

CREATE INDEX budget_request_requester ON budget_request (requester_subject, created_at DESC, id DESC);

CREATE TABLE budget_raise (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    gateway text NOT NULL,
    month text NOT NULL CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    actor text NOT NULL,
    actor_subject text NOT NULL DEFAULT '',
    actor_issuer text NOT NULL DEFAULT '',
    target_kind text NOT NULL CHECK (target_kind IN ('budget', 'key')),
    descriptor text[] NOT NULL,
    budget_values text[] NOT NULL,
    requested_units bigint NOT NULL CHECK (requested_units > 0),
    units bigint NOT NULL CHECK (units > 0 AND units <= requested_units),
    counter_units bigint NOT NULL CHECK (counter_units >= 0),
    reason text NOT NULL,
    request_id bigint REFERENCES budget_request (id),
    idempotency_key text CHECK (idempotency_key <> ''),
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'applied', 'failed', 'unknown')),
    error text NOT NULL DEFAULT '',
    remaining_units bigint CHECK (remaining_units >= 0),
    done_at timestamptz,
    CHECK ((state = 'pending') = (done_at IS NULL))
);

CREATE UNIQUE INDEX budget_raise_request ON budget_raise (request_id) WHERE state IN ('pending', 'applied');

CREATE UNIQUE INDEX budget_raise_idempotency ON budget_raise (gateway, idempotency_key);

CREATE INDEX budget_raise_target ON budget_raise (gateway, month, target_kind, descriptor, budget_values);

CREATE INDEX budget_raise_pending ON budget_raise (created_at) WHERE state = 'pending';

ALTER TABLE budget_audit DROP CONSTRAINT budget_audit_kind_check;

ALTER TABLE budget_audit ADD CONSTRAINT budget_audit_kind_check
    CHECK (kind IN ('amount', 'request', 'decline', 'raise'));

ALTER TABLE budget_audit
    ADD COLUMN target_kind text CHECK (target_kind IN ('budget', 'key')),
    ADD COLUMN request_id bigint,
    ADD COLUMN raise_id bigint,
    ADD COLUMN result text NOT NULL DEFAULT 'done' CHECK (result IN ('done', 'failed', 'pending', 'unknown')),
    ADD COLUMN error text NOT NULL DEFAULT '';

ALTER TABLE budget_audit ADD CONSTRAINT budget_audit_target_kind
    CHECK ((kind = 'amount') = (target_kind IS NULL));
