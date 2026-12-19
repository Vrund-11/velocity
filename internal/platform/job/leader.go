package job

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// RunAdvisoryLocked acquires a session-level pg_try_advisory_lock on a dedicated pool connection,
// claims a (job, slot) fencing row in job_runs, and runs fn at most once across replicas.
func RunAdvisoryLocked(ctx context.Context, pool *pgxpool.Pool, lockKey int64, jobName string, slot time.Time, fn func(context.Context) (int, error)) (bool, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return false, fmt.Errorf("acquire dedicated lock conn: %w", err)
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1)`, lockKey).Scan(&locked); err != nil {
		return false, fmt.Errorf("try advisory lock: %w", err)
	}
	if !locked {
		return false, nil
	}
	defer func() {
		uCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = conn.Exec(uCtx, `SELECT pg_advisory_unlock($1)`, lockKey)
	}()

	tag, err := conn.Exec(ctx, `
		INSERT INTO job_runs (job, slot, status)
		VALUES ($1, $2, 'running')
		ON CONFLICT (job, slot) DO NOTHING`,
		jobName, slot.UTC(),
	)
	if err != nil {
		return false, fmt.Errorf("claim job slot: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}

	discrepancies, runErr := fn(ctx)
	status := "completed"
	if runErr != nil {
		status = "failed"
	}
	_, uErr := conn.Exec(context.Background(), `
		UPDATE job_runs
		SET status = $3, discrepancies = $4, finished_at = now()
		WHERE job = $1 AND slot = $2`,
		jobName, slot.UTC(), status, discrepancies,
	)
	if runErr != nil {
		return true, runErr
	}
	if uErr != nil {
		return true, fmt.Errorf("update job_runs: %w", uErr)
	}
	return true, nil
}
