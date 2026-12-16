CREATE TABLE alert (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    rule text NOT NULL,
    gateway text NOT NULL,
    subject text NOT NULL,
    real_model text NOT NULL DEFAULT '',
    threshold integer NOT NULL DEFAULT 0,
    month date NOT NULL,
    channel text NOT NULL,
    status text NOT NULL CHECK (status IN ('sent', 'failed')),
    attempts integer NOT NULL DEFAULT 1,
    error text NOT NULL DEFAULT '',
    message text NOT NULL,
    first_at timestamptz NOT NULL DEFAULT now(),
    last_at timestamptz NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX alert_once ON alert (rule, gateway, subject, real_model, threshold, month) WHERE rule <> 'test';

CREATE INDEX alert_last_at ON alert (last_at DESC, id DESC);
