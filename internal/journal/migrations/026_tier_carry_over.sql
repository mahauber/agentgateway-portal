ALTER TABLE journal_event ADD COLUMN tier text;

CREATE TABLE journal_tier (
    month date NOT NULL,
    gateway text NOT NULL,
    caller_id text NOT NULL,
    tier text NOT NULL,
    tiers text[] NOT NULL,
    last_call_at timestamptz NOT NULL,
    PRIMARY KEY (month, gateway, caller_id)
);

CREATE INDEX journal_tier_changed ON journal_tier (month, gateway) WHERE cardinality(tiers) > 1;

CREATE TABLE budget_carry_over (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    gateway text NOT NULL,
    month text NOT NULL CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    descriptor text[] NOT NULL,
    person text NOT NULL,
    tier text NOT NULL,
    units bigint NOT NULL,
    counter_units bigint NOT NULL CHECK (counter_units >= 0),
    total_units bigint NOT NULL,
    tiers text[] NOT NULL DEFAULT '{}',
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'applied', 'failed', 'unknown', 'lost')),
    error text NOT NULL DEFAULT '',
    done_at timestamptz,
    CHECK ((state = 'pending') = (done_at IS NULL))
);

CREATE UNIQUE INDEX budget_carry_over_open ON budget_carry_over (gateway, month, descriptor, person)
    WHERE state IN ('pending', 'unknown');

CREATE INDEX budget_carry_over_person ON budget_carry_over (gateway, month, person);

ALTER TABLE budget_audit DROP CONSTRAINT budget_audit_kind_check;

ALTER TABLE budget_audit ADD CONSTRAINT budget_audit_kind_check
    CHECK (kind IN ('amount', 'request', 'decline', 'raise', 'carry_over'));

ALTER TABLE budget_audit DROP CONSTRAINT budget_audit_units_check;

ALTER TABLE budget_audit ADD CONSTRAINT budget_audit_units_check CHECK (units >= 0 OR kind = 'carry_over');
