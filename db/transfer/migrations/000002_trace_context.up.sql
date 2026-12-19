BEGIN;

ALTER TABLE transfers ADD COLUMN trace_context JSONB;
ALTER TABLE outbox ADD COLUMN trace_context JSONB;

COMMIT;
