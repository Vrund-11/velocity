BEGIN;

DELETE FROM accounts WHERE kind = 'system' AND name = 'settlement';

DROP INDEX IF EXISTS idx_accounts_system_name_currency;
DROP INDEX IF EXISTS idx_accounts_wallet_owner_currency;

ALTER TABLE accounts DROP CONSTRAINT IF EXISTS chk_accounts_kind_owner;
ALTER TABLE accounts DROP COLUMN IF EXISTS kind;

DROP TYPE IF EXISTS account_kind;

COMMIT;
