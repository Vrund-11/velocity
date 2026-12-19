package wallet

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vrundupadhyay/payments/internal/platform/job"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

const reconcileAdvisoryLockKey int64 = 9001001

// Reconcile runs a REPEATABLE READ ledger + outbox SLA check and updates reconciliation_discrepancies.
func Reconcile(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	discrepancies := 0
	if err := postgres.CheckBooks(ctx, pool); err != nil {
		discrepancies++
	}

	// Check outbox SLA (no unpublished rows older than 5 minutes).
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return discrepancies, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var staleOutbox int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*)::int
		FROM outbox
		WHERE published_at IS NULL AND created_at < now() - interval '5 minutes'`).Scan(&staleOutbox); err != nil {
		return discrepancies, err
	}
	if staleOutbox > 0 {
		discrepancies += staleOutbox
	}

	telemetry.RecordReconciliationDiscrepancies(discrepancies)
	return discrepancies, nil
}

// RunReconcileSlot runs Reconcile under advisory lock + job_runs fencing for the given hour/day slot.
func RunReconcileSlot(ctx context.Context, pool *pgxpool.Pool, slot time.Time, logger *slog.Logger) (bool, int, error) {
	var found int
	ran, err := job.RunAdvisoryLocked(ctx, pool, reconcileAdvisoryLockKey, "wallet_reconcile", slot, func(rCtx context.Context) (int, error) {
		n, rErr := Reconcile(rCtx, pool)
		found = n
		return n, rErr
	})
	if err != nil && logger != nil {
		logger.ErrorContext(ctx, "reconciliation run failed", "slot", slot, "err", err)
	} else if ran && logger != nil {
		logger.InfoContext(ctx, "reconciliation finished", "slot", slot, "discrepancies", found)
	}
	return ran, found, err
}

// StartReconciler ticks hourly to run leader-elected wallet reconciliation.
func StartReconciler(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			slot := now.UTC().Truncate(24 * time.Hour)
			_, _, _ = RunReconcileSlot(ctx, pool, slot, logger)
		}
	}
}
