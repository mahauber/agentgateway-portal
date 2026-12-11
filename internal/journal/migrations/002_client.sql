ALTER TABLE journal_event ADD COLUMN client text NOT NULL DEFAULT 'unknown';

ALTER TABLE journal_daily ADD COLUMN client text NOT NULL DEFAULT 'unknown';

ALTER TABLE journal_daily
    DROP CONSTRAINT journal_daily_pkey,
    ADD PRIMARY KEY (caller_kind, caller_id, day, cost_center, model, real_model, client);

CREATE INDEX journal_event_caller ON journal_event (caller_kind, caller_id, occurred_at);
