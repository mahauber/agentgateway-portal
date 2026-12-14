ALTER TABLE journal_event ADD COLUMN duration_ms integer;

CREATE INDEX journal_event_cost_center ON journal_event (cost_center, occurred_at, request_id);
CREATE INDEX journal_event_model ON journal_event (model, occurred_at, request_id);
CREATE INDEX journal_event_client ON journal_event (client, occurred_at, request_id);
CREATE INDEX journal_event_unpriced ON journal_event (occurred_at, request_id) WHERE unpriced;
