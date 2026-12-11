ALTER TABLE journal_event
    ADD COLUMN cost_input_eur numeric NOT NULL DEFAULT 0 CHECK (cost_input_eur >= 0),
    ADD COLUMN cost_output_eur numeric NOT NULL DEFAULT 0 CHECK (cost_output_eur >= 0),
    ADD COLUMN cost_cache_read_eur numeric NOT NULL DEFAULT 0 CHECK (cost_cache_read_eur >= 0),
    ADD COLUMN cost_cache_write_eur numeric NOT NULL DEFAULT 0 CHECK (cost_cache_write_eur >= 0),
    ADD CONSTRAINT journal_event_cost_split CHECK (
        cost_input_eur + cost_output_eur + cost_cache_read_eur + cost_cache_write_eur IN (0, cost_eur)
    );

ALTER TABLE journal_daily
    ADD COLUMN cost_input_eur numeric NOT NULL DEFAULT 0,
    ADD COLUMN cost_output_eur numeric NOT NULL DEFAULT 0,
    ADD COLUMN cost_cache_read_eur numeric NOT NULL DEFAULT 0,
    ADD COLUMN cost_cache_write_eur numeric NOT NULL DEFAULT 0;
