ALTER TABLE journal_event
    ADD COLUMN unpriced boolean NOT NULL DEFAULT false,
    ADD CONSTRAINT journal_event_unpriced_free CHECK (NOT unpriced OR cost_eur = 0);

ALTER TABLE journal_daily
    ADD COLUMN unpriced_requests bigint NOT NULL DEFAULT 0 CHECK (unpriced_requests >= 0);
