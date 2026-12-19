BEGIN;

ALTER TABLE transfers DROP CONSTRAINT IF EXISTS transfers_state_check;
ALTER TABLE transfers
    ADD CONSTRAINT transfers_state_check
    CHECK (state IN ('pending', 'funds_held', 'in_review', 'completed', 'compensating', 'reversed', 'failed'));

CREATE TABLE risk_decisions (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transfer_id UUID NOT NULL REFERENCES transfers(id),
    decision    TEXT NOT NULL CHECK (decision IN ('allow', 'review', 'deny')),
    reasons     TEXT[] NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_risk_decisions_transfer ON risk_decisions (transfer_id);

COMMIT;
