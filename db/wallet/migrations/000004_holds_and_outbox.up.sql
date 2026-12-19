BEGIN;

ALTER TABLE accounts ADD COLUMN frozen BOOLEAN NOT NULL DEFAULT false;

INSERT INTO accounts (name, currency, normal_balance, kind) VALUES
    ('holds', 'USD', 'debit', 'system'),
    ('holds', 'EUR', 'debit', 'system'),
    ('holds', 'GBP', 'debit', 'system'),
    ('holds', 'JPY', 'debit', 'system');

CREATE TABLE holds (
    id         UUID PRIMARY KEY,
    wallet_id  UUID NOT NULL REFERENCES accounts(id),
    amount     BIGINT NOT NULL CHECK (amount > 0),
    currency   CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    status     TEXT NOT NULL CHECK (status IN ('held', 'captured', 'released')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    settled_at TIMESTAMPTZ
);

CREATE INDEX idx_holds_wallet_status ON holds (wallet_id, status);

CREATE TABLE outbox (
    seq          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    event_id     UUID UNIQUE NOT NULL,
    subject      TEXT NOT NULL,
    payload      JSONB NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    published_at TIMESTAMPTZ
);

CREATE INDEX idx_outbox_unpublished ON outbox (seq) WHERE published_at IS NULL;

CREATE OR REPLACE FUNCTION notify_outbox()
RETURNS TRIGGER AS $$
BEGIN
    PERFORM pg_notify('outbox', '');
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_notify_outbox
    AFTER INSERT ON outbox
    FOR EACH ROW
    EXECUTE FUNCTION notify_outbox();

COMMIT;
