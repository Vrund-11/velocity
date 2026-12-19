BEGIN;

DROP VIEW IF EXISTS account_balances;

DROP TRIGGER IF EXISTS trg_immutable_entries ON entries;
DROP TRIGGER IF EXISTS trg_immutable_transactions ON transactions;
DROP FUNCTION IF EXISTS prevent_ledger_mutation();

DROP TRIGGER IF EXISTS trg_check_entry_balance ON entries;
DROP TRIGGER IF EXISTS trg_check_tx_balance ON transactions;
DROP FUNCTION IF EXISTS check_transaction_balance();

DROP TABLE IF EXISTS entries;
DROP TABLE IF EXISTS transactions;
DROP TABLE IF EXISTS accounts;

DROP TYPE IF EXISTS entry_direction;

COMMIT;
