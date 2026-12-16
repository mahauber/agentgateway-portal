CREATE TABLE budget_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz NOT NULL DEFAULT now(),
    gateway text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('amount')),
    actor text NOT NULL,
    actor_subject text NOT NULL DEFAULT '',
    actor_issuer text NOT NULL DEFAULT '',
    descriptor text[] NOT NULL,
    budget_values text[] NOT NULL,
    month text NOT NULL CHECK (month ~ '^[0-9]{4}-(0[1-9]|1[0-2])$'),
    units bigint CHECK (units >= 0),
    previous_units bigint CHECK (previous_units >= 0),
    reason text NOT NULL
);

CREATE INDEX budget_audit_at ON budget_audit (gateway, at DESC, id DESC);

CREATE FUNCTION budget_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'budget_audit is append-only';
END;
$$;

CREATE TRIGGER budget_audit_no_change BEFORE UPDATE OR DELETE ON budget_audit
    FOR EACH ROW EXECUTE FUNCTION budget_audit_append_only();

CREATE TRIGGER budget_audit_no_truncate BEFORE TRUNCATE ON budget_audit
    FOR EACH STATEMENT EXECUTE FUNCTION budget_audit_append_only();
