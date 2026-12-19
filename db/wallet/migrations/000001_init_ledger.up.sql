BEGIN;

CREATE TYPE entry_direction AS ENUM ('debit', 'credit');

CREATE TABLE accounts (
    id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id       UUID,
    name           TEXT NOT NULL,
    currency       CHAR(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    normal_balance entry_direction NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (id, currency)
);

CREATE INDEX idx_accounts_owner_id ON accounts (owner_id);

CREATE TABLE transactions (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    description TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE entries (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    transaction_id UUID NOT NULL REFERENCES transactions(id),
    account_id     UUID NOT NULL,
    direction      entry_direction NOT NULL,
    amount         BIGINT NOT NULL CHECK (amount > 0),
    currency       CHAR(3) NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (account_id, currency) REFERENCES accounts(id, currency)
);

CREATE INDEX idx_entries_transaction_id ON entries (transaction_id);
CREATE INDEX idx_entries_account_id ON entries (account_id);

CREATE OR REPLACE FUNCTION check_transaction_balance()
RETURNS TRIGGER AS $$
DECLARE
    tx_id UUID;
    entry_count INTEGER;
    unbalanced_count INTEGER;
BEGIN
    IF TG_TABLE_NAME = 'transactions' THEN
        tx_id := NEW.id;
    ELSE
        tx_id := NEW.transaction_id;
    END IF;

    SELECT COUNT(*) INTO entry_count
    FROM entries
    WHERE transaction_id = tx_id;

    IF entry_count = 0 THEN
        RAISE EXCEPTION 'transaction % has zero entries', tx_id
            USING ERRCODE = '23514';
    END IF;

    SELECT COUNT(*) INTO unbalanced_count
    FROM (
        SELECT currency
        FROM entries
        WHERE transaction_id = tx_id
        GROUP BY currency
        HAVING SUM(CASE WHEN direction = 'debit' THEN amount ELSE 0 END)
            <> SUM(CASE WHEN direction = 'credit' THEN amount ELSE 0 END)
    ) AS unbalanced;

    IF unbalanced_count > 0 THEN
        RAISE EXCEPTION 'transaction % is unbalanced (debits != credits)', tx_id
            USING ERRCODE = '23514';
    END IF;

    RETURN NULL;
END;
$$ LANGUAGE plpgsql;

CREATE CONSTRAINT TRIGGER trg_check_tx_balance
    AFTER INSERT ON transactions
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
    EXECUTE FUNCTION check_transaction_balance();

CREATE CONSTRAINT TRIGGER trg_check_entry_balance
    AFTER INSERT ON entries
    DEFERRABLE INITIALLY DEFERRED
    FOR EACH ROW
    EXECUTE FUNCTION check_transaction_balance();

CREATE OR REPLACE FUNCTION prevent_ledger_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'ledger is append-only; post a reversing transaction';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_immutable_transactions
    BEFORE UPDATE OR DELETE ON transactions
    FOR EACH ROW
    EXECUTE FUNCTION prevent_ledger_mutation();

CREATE TRIGGER trg_immutable_entries
    BEFORE UPDATE OR DELETE ON entries
    FOR EACH ROW
    EXECUTE FUNCTION prevent_ledger_mutation();

CREATE VIEW account_balances AS
SELECT
    a.id AS account_id,
    a.currency,
    COALESCE(SUM(CASE WHEN e.direction = a.normal_balance THEN e.amount ELSE -e.amount END), 0)::BIGINT AS balance
FROM accounts a
LEFT JOIN entries e ON e.account_id = a.id
GROUP BY a.id, a.currency;

COMMIT;
