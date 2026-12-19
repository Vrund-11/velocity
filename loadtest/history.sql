-- Seeds 1,000,000 historical ledger entries (500,000 balanced pairs) for statement & index benchmarking.
BEGIN;

WITH seed_accounts AS (
    INSERT INTO accounts (owner_id, name, currency, normal_balance, kind)
    VALUES
        (gen_random_uuid(), 'PerfWalletA', 'USD', 'credit', 'wallet'),
        (gen_random_uuid(), 'PerfWalletB', 'USD', 'credit', 'wallet')
    RETURNING id
),
pairs AS (
    SELECT
        (SELECT id FROM seed_accounts LIMIT 1) AS acc_a,
        (SELECT id FROM seed_accounts OFFSET 1 LIMIT 1) AS acc_b
),
txs AS (
    INSERT INTO transactions (id, description, created_at)
    SELECT
        gen_random_uuid(),
        'seed-history-' || g,
        now() - (g || ' seconds')::interval
    FROM generate_series(1, 500000) AS g
    RETURNING id, created_at
)
INSERT INTO entries (transaction_id, account_id, direction, amount, currency, created_at)
SELECT t.id, p.acc_a, 'debit'::entry_direction, 100, 'USD', t.created_at
FROM txs t CROSS JOIN pairs p
UNION ALL
SELECT t.id, p.acc_b, 'credit'::entry_direction, 100, 'USD', t.created_at
FROM txs t CROSS JOIN pairs p;

COMMIT;
