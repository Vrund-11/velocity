BEGIN;

DROP TRIGGER IF EXISTS trg_notify_outbox ON outbox;
DROP FUNCTION IF EXISTS notify_outbox();
DROP INDEX IF EXISTS idx_outbox_unpublished;
DROP TABLE IF EXISTS outbox;

DROP INDEX IF EXISTS idx_holds_wallet_status;
DROP TABLE IF EXISTS holds;

DELETE FROM accounts WHERE kind = 'system' AND name = 'holds';
ALTER TABLE accounts DROP COLUMN IF EXISTS frozen;

COMMIT;
