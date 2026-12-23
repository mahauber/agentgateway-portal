CREATE OR REPLACE FUNCTION budget_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        IF OLD.at < NULLIF(current_setting('agentgateway_portal.audit_retention_before', true), '')::timestamptz THEN
            RETURN OLD;
        END IF;
    END IF;

    RAISE EXCEPTION 'budget_audit is append-only';
END;
$$;
