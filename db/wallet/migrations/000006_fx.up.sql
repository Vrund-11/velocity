BEGIN;

INSERT INTO accounts (name, currency, normal_balance, kind) VALUES
    ('house_fx', 'USD', 'debit', 'system'),
    ('house_fx', 'EUR', 'debit', 'system'),
    ('house_fx', 'GBP', 'debit', 'system'),
    ('house_fx', 'JPY', 'debit', 'system'),
    ('fees', 'USD', 'credit', 'system'),
    ('fees', 'EUR', 'credit', 'system'),
    ('fees', 'GBP', 'credit', 'system'),
    ('fees', 'JPY', 'credit', 'system');

CREATE TABLE fx_rates (
    base_currency  CHAR(3) NOT NULL CHECK (base_currency ~ '^[A-Z]{3}$'),
    quote_currency CHAR(3) NOT NULL CHECK (quote_currency ~ '^[A-Z]{3}$'),
    rate_scaled    BIGINT NOT NULL CHECK (rate_scaled > 0),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (base_currency, quote_currency)
);

-- Seed dev rates scaled by 10^10 (human major-to-major rate * 1e10).
INSERT INTO fx_rates (base_currency, quote_currency, rate_scaled) VALUES
    ('USD', 'EUR',  9200000000),
    ('EUR', 'USD', 10869565217),
    ('USD', 'GBP',  7900000000),
    ('GBP', 'USD', 12658227848),
    ('USD', 'JPY', 1500000000000),
    ('JPY', 'USD',    66666667),
    ('EUR', 'GBP',  8586956522),
    ('GBP', 'EUR', 11645569620),
    ('EUR', 'JPY', 1630434782609),
    ('JPY', 'EUR',    61333333),
    ('GBP', 'JPY', 1898734177215),
    ('JPY', 'GBP',    52666667);

CREATE TABLE fx_quotes (
    id            UUID PRIMARY KEY,
    user_id       UUID NOT NULL,
    from_currency CHAR(3) NOT NULL CHECK (from_currency ~ '^[A-Z]{3}$'),
    to_currency   CHAR(3) NOT NULL CHECK (to_currency ~ '^[A-Z]{3}$'),
    rate_scaled   BIGINT NOT NULL CHECK (rate_scaled > 0),
    fee_bps       INT NOT NULL CHECK (fee_bps >= 0),
    expires_at    TIMESTAMPTZ NOT NULL,
    used_at       TIMESTAMPTZ
);

CREATE INDEX idx_fx_quotes_user ON fx_quotes (user_id);

COMMIT;
