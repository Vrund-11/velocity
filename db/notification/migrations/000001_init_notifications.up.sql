BEGIN;

CREATE TABLE notifications (
    event_id UUID PRIMARY KEY,
    user_id  UUID NOT NULL,
    channel  TEXT NOT NULL,
    sent_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE dead_letters (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    stream     TEXT NOT NULL,
    subject    TEXT NOT NULL,
    event_id   UUID,
    payload    JSONB NOT NULL,
    error      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMIT;
