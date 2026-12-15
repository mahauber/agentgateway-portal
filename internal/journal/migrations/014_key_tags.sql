ALTER TABLE journal_event ADD COLUMN tags jsonb;

CREATE INDEX journal_event_tags ON journal_event USING gin (tags jsonb_path_ops) WHERE tags IS NOT NULL;

ALTER TABLE journal_daily
    ADD COLUMN tags jsonb,
    ADD COLUMN tags_at timestamptz;
