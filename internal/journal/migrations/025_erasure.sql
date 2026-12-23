ALTER TABLE person_request
    ADD COLUMN erased_id text UNIQUE,
    ADD COLUMN actions text CHECK (actions IN ('keep', 'replace')),
    ADD COLUMN own boolean NOT NULL DEFAULT false,
    ADD COLUMN ids jsonb,
    ADD COLUMN counts jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN remaining jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN errors jsonb NOT NULL DEFAULT '{}',
    ADD COLUMN passes integer NOT NULL DEFAULT 0,
    ADD COLUMN first_pass_at timestamptz,
    ADD COLUMN last_pass_at timestamptz,
    ADD COLUMN next_pass_at timestamptz,
    ADD CONSTRAINT person_request_erasure CHECK ((kind = 'erasure') = (actions IS NOT NULL)),
    ADD CONSTRAINT person_request_own CHECK (NOT own OR kind = 'erasure' AND actions = 'keep'),
    ADD CONSTRAINT person_request_erased_id CHECK ((erased_id IS NOT NULL) = (kind = 'erasure' AND (state = 'open' OR NOT own))),
    ADD CONSTRAINT person_request_ids CHECK ((kind = 'erasure' AND state = 'open') = (ids IS NOT NULL));

CREATE INDEX person_request_due ON person_request (next_pass_at) WHERE kind = 'erasure' AND state = 'open';

CREATE OR REPLACE FUNCTION budget_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    person CONSTANT text[] := ARRAY['actor', 'actor_subject', 'budget_values', 'reason'];
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.at < NULLIF(current_setting('agentgateway_portal.audit_retention_before', true), '')::timestamptz THEN
            RETURN OLD;
        END IF;
    ELSIF TG_OP = 'UPDATE' THEN
        IF NULLIF(current_setting('agentgateway_portal.erasure', true), '') IS NOT NULL
            AND to_jsonb(NEW) - person = to_jsonb(OLD) - person THEN
            RETURN NEW;
        END IF;
    END IF;

    RAISE EXCEPTION 'budget_audit is append-only';
END;
$$;
