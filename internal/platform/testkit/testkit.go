package testkit

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcnats "github.com/testcontainers/testcontainers-go/modules/nats"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"github.com/vrundupadhyay/payments/db"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
)

// PostgresEnv owns an ephemeral Postgres 17 container migrated for one service.
type PostgresEnv struct {
	Container *tcpostgres.PostgresContainer
	DSN       string
	Pool      *pgxpool.Pool
}

// Close releases pool connections and terminates the container.
func (p *PostgresEnv) Close() {
	if p == nil {
		return
	}
	if p.Pool != nil {
		p.Pool.Close()
	}
	if p.Container != nil {
		_ = testcontainers.TerminateContainer(p.Container)
	}
}

// StartPostgres launches an isolated Postgres 17 container and runs embedded migrations for service.
func StartPostgres(ctx context.Context, service string) (*PostgresEnv, error) {
	ctr, err := tcpostgres.Run(ctx,
		"postgres:17-alpine",
		tcpostgres.WithDatabase(service),
		tcpostgres.WithUsername("payments"),
		tcpostgres.WithPassword("payments"),
		tcpostgres.BasicWaitStrategies(),
	)
	if err != nil {
		return nil, fmt.Errorf("start postgres container (%s): %w", service, err)
	}
	dsn, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, fmt.Errorf("postgres dsn (%s): %w", service, err)
	}
	if err := db.MigrateService(dsn, service); err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, err
	}
	pool, err := postgres.NewPool(ctx, dsn, 20)
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, err
	}
	return &PostgresEnv{Container: ctr, DSN: dsn, Pool: pool}, nil
}

// RedisEnv owns an ephemeral Redis 8 container returning host:port Addr.
type RedisEnv struct {
	Container *tcredis.RedisContainer
	Addr      string
}

func (r *RedisEnv) Close() {
	if r != nil && r.Container != nil {
		_ = testcontainers.TerminateContainer(r.Container)
	}
}

// StartRedis launches an isolated Redis 8 container.
func StartRedis(ctx context.Context) (*RedisEnv, error) {
	ctr, err := tcredis.Run(ctx, "redis:8-alpine")
	if err != nil {
		return nil, fmt.Errorf("start redis container: %w", err)
	}
	raw, err := ctr.ConnectionString(ctx)
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, err
	}
	addr := strings.TrimPrefix(raw, "redis://")
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		addr = u.Host
	}
	return &RedisEnv{Container: ctr, Addr: addr}, nil
}

// NATSEnv owns an ephemeral NATS 2.11 JetStream container.
type NATSEnv struct {
	Container *tcnats.NATSContainer
	URL       string
}

func (n *NATSEnv) Close() {
	if n != nil && n.Container != nil {
		_ = testcontainers.TerminateContainer(n.Container)
	}
}

// StartNATS launches an isolated NATS 2.11 JetStream container.
func StartNATS(ctx context.Context) (*NATSEnv, error) {
	ctr, err := tcnats.Run(ctx, "nats:2.11-alpine")
	if err != nil {
		return nil, fmt.Errorf("start nats container: %w", err)
	}
	u, err := ctr.ConnectionString(ctx)
	if err != nil {
		_ = testcontainers.TerminateContainer(ctr)
		return nil, err
	}
	return &NATSEnv{Container: ctr, URL: u}, nil
}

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

// RegisterCheckBooks registers CheckBooks as a t.Cleanup invariant gate.
func RegisterCheckBooks(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := CheckBooks(ctx, pool); err != nil {
			t.Fatalf("checkBooks cleanup audit failed: %v", err)
		}
	})
}

// MainOpts declares ephemeral Testcontainers dependencies needed once per package TestMain.
type MainOpts struct {
	PostgresServices []string
	Redis            bool
}

// RunMain starts requested Testcontainers once per package unless -short or env DSN overrides are set.
func RunMain(m *testing.M, opts MainOpts) int {
	flag.Parse()
	if testing.Short() {
		return m.Run()
	}

	ctx := context.Background()
	var cleanups []func()
	defer func() {
		for i := len(cleanups) - 1; i >= 0; i-- {
			cleanups[i]()
		}
	}()

	for _, svc := range opts.PostgresServices {
		envKey := "TEST_" + strings.ToUpper(svc) + "_DB_DSN"
		if os.Getenv(envKey) != "" {
			continue
		}
		pgEnv, err := StartPostgres(ctx, svc)
		if err != nil {
			log.Printf("testkit skipping/failing setup for %s postgres: %v", svc, err)
			return m.Run()
		}
		_ = os.Setenv(envKey, pgEnv.DSN)
		cleanups = append(cleanups, pgEnv.Close)
	}

	if opts.Redis && os.Getenv("TEST_REDIS_ADDR") == "" {
		rEnv, err := StartRedis(ctx)
		if err != nil {
			log.Printf("testkit skipping/failing setup for redis: %v", err)
			return m.Run()
		}
		_ = os.Setenv("TEST_REDIS_ADDR", rEnv.Addr)
		cleanups = append(cleanups, rEnv.Close)
	}

	return m.Run()
}
