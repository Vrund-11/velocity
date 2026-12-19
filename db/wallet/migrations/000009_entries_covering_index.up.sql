-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_entries_account_time
    ON entries (account_id, created_at DESC, id DESC) INCLUDE (direction, amount);
