package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// CheckBooks runs an MVCC-consistent ledger audit on the wallet database, asserting:
// 1. SUM(debit) == SUM(credit) for every currency
// 2. No user wallet (kind = 'wallet') has negative balance
// 3. -holds_balance == SUM(amount) of open holds (status = 'held') per currency
func CheckBooks(ctx context.Context, pool *pgxpool.Pool) error {
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return fmt.Errorf("checkBooks begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Global double-entry zero-sum per currency
	rows, err := tx.Query(ctx, `
		SELECT currency,
		       COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount ELSE 0 END), 0)::bigint AS debits,
		       COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE 0 END), 0)::bigint AS credits
		FROM entries
		GROUP BY currency
		HAVING COALESCE(SUM(CASE WHEN direction = 'debit' THEN amount ELSE 0 END), 0)
		    <> COALESCE(SUM(CASE WHEN direction = 'credit' THEN amount ELSE 0 END), 0)`)
	if err != nil {
		return fmt.Errorf("checkBooks zero-sum query: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		var cur string
		var dr, cr int64
		_ = rows.Scan(&cur, &dr, &cr)
		return fmt.Errorf("double-entry imbalance for %s: debits=%d credits=%d", cur, dr, cr)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()

	// 2. Zero negative user wallets
	var badID uuid.UUID
	var badCur string
	var badBal int64
	err = tx.QueryRow(ctx, `
		SELECT a.id, a.currency, ab.balance
		FROM accounts a
		JOIN account_balances ab ON ab.account_id = a.id
		WHERE a.kind = 'wallet' AND ab.balance < 0
		LIMIT 1`).Scan(&badID, &badCur, &badBal)
	if err == nil {
		return fmt.Errorf("negative wallet %s (%s): balance=%d", badID, badCur, badBal)
	}
	if err != pgx.ErrNoRows {
		return fmt.Errorf("checkBooks negative wallet query: %w", err)
	}

	// 3. System holds account == -SUM(open holds) per currency
	var mismatchCur string
	var holdsBal, openHolds int64
	err = tx.QueryRow(ctx, `
		SELECT a.currency,
		       ab.balance,
		       COALESCE((SELECT SUM(h.amount)::bigint FROM holds h WHERE h.status = 'held' AND h.currency = a.currency), 0) AS open_holds
		FROM accounts a
		JOIN account_balances ab ON ab.account_id = a.id
		WHERE a.kind = 'system' AND a.name = 'holds'
		  AND -ab.balance <> COALESCE((SELECT SUM(h.amount)::bigint FROM holds h WHERE h.status = 'held' AND h.currency = a.currency), 0)
		LIMIT 1`).Scan(&mismatchCur, &holdsBal, &openHolds)
	if err == nil {
		return fmt.Errorf("holds invariant mismatch (%s): -holds_balance=%d open_holds=%d", mismatchCur, -holdsBal, openHolds)
	}
	if err != pgx.ErrNoRows {
		return fmt.Errorf("checkBooks holds query: %w", err)
	}

	return nil
}
