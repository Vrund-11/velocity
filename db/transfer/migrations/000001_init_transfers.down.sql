BEGIN;

DROP TRIGGER IF EXISTS trg_notify_outbox ON outbox;
DROP FUNCTION IF EXISTS notify_outbox();
DROP INDEX IF EXISTS idx_outbox_unpublished;
DROP TABLE IF EXISTS outbox;
DROP INDEX IF EXISTS idx_transfer_steps_transfer_id;
DROP TABLE IF EXISTS transfer_steps;
DROP INDEX IF EXISTS idx_transfers_due;
DROP TABLE IF EXISTS transfers;

COMMIT;
