-- migrate:no-transaction
DROP INDEX CONCURRENTLY IF EXISTS idx_entries_account_time;
