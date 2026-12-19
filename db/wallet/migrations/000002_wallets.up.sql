BEGIN;

CREATE TYPE account_kind AS ENUM ('wallet', 'system');

ALTER TABLE accounts
    ADD COLUMN kind account_kind NOT NULL DEFAULT 'wallet';

ALTER TABLE accounts
    ADD CONSTRAINT chk_accounts_kind_owner CHECK (
        (kind = 'wallet' AND owner_id IS NOT NULL)
        OR (kind = 'system' AND owner_id IS NULL)
    );

CREATE UNIQUE INDEX idx_accounts_wallet_owner_currency
    ON accounts (owner_id, currency)
    WHERE kind = 'wallet';

CREATE UNIQUE INDEX idx_accounts_system_name_currency
    ON accounts (name, currency)
    WHERE kind = 'system';

INSERT INTO accounts (name, currency, normal_balance, kind) VALUES
    ('settlement', 'USD', 'debit', 'system'),
    ('settlement', 'EUR', 'debit', 'system'),
    ('settlement', 'GBP', 'debit', 'system'),
    ('settlement', 'JPY', 'debit', 'system');

COMMIT;
