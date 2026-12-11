CREATE TABLE journal_event (
    occurred_at timestamptz NOT NULL,
    input_tokens bigint NOT NULL CHECK (input_tokens >= 0),
    output_tokens bigint NOT NULL CHECK (output_tokens >= 0),
    http_status smallint CHECK (http_status BETWEEN 100 AND 999),
    request_id text NOT NULL,
    caller_kind text NOT NULL CHECK (caller_kind IN ('agent', 'person', 'machine', 'virtual_key')),
    caller_id text NOT NULL,
    cost_center text NOT NULL,
    model text NOT NULL,
    real_model text NOT NULL,
    cost_eur numeric NOT NULL CHECK (cost_eur >= 0),
    PRIMARY KEY (occurred_at, request_id)
) PARTITION BY RANGE (occurred_at);

CREATE TABLE journal_daily (
    day date NOT NULL,
    requests bigint NOT NULL,
    input_tokens bigint NOT NULL,
    output_tokens bigint NOT NULL,
    caller_kind text NOT NULL,
    caller_id text NOT NULL,
    cost_center text NOT NULL,
    model text NOT NULL,
    real_model text NOT NULL,
    cost_eur numeric NOT NULL,
    PRIMARY KEY (caller_kind, caller_id, day, cost_center, model, real_model)
);

CREATE INDEX journal_daily_day ON journal_daily (day);
