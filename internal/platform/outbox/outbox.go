package outbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/vrundupadhyay/payments/internal/platform/events"
)

// AppendEventTx writes an event into the local service's outbox inside tx.
func AppendEventTx(ctx context.Context, tx pgx.Tx, eventType string, aggregateID uuid.UUID, data any) (events.Envelope, error) {
	env, payload, err := events.NewEnvelope(eventType, aggregateID, data)
	if err != nil {
		return events.Envelope{}, err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (event_id, subject, payload)
		VALUES ($1, $2, $3)`,
		env.ID, eventType, payload,
	); err != nil {
		return events.Envelope{}, fmt.Errorf("insert outbox: %w", err)
	}
	return env, nil
}

// Relay publishes unpublished outbox rows reliably using LISTEN outbox + fallback polling.
type Relay struct {
	pool         *pgxpool.Pool
	js           jetstream.JetStream
	logger       *slog.Logger
	pollInterval time.Duration
	batchSize    int
}

func NewRelay(pool *pgxpool.Pool, js jetstream.JetStream, logger *slog.Logger) *Relay {
	return &Relay{
		pool:         pool,
		js:           js,
		logger:       logger,
		pollInterval: 500 * time.Millisecond,
		batchSize:    100,
	}
}

func (r *Relay) Run(ctx context.Context) error {
	// Drain any existing backlog at startup
	if _, err := r.DrainOnce(ctx); err != nil {
		r.logger.WarnContext(ctx, "initial outbox drain failed", "err", err)
	}

	notifyCh := make(chan struct{}, 1)
	go r.listenLoop(ctx, notifyCh)

	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-notifyCh:
			r.drainUntilEmpty(ctx)
		case <-ticker.C:
			r.drainUntilEmpty(ctx)
		}
	}
}

func (r *Relay) listenLoop(ctx context.Context, notifyCh chan<- struct{}) {
	for {
		if ctx.Err() != nil {
			return
		}
		if err := r.listenOnce(ctx, notifyCh); err != nil && !errors.Is(err, context.Canceled) {
			r.logger.WarnContext(ctx, "outbox LISTEN loop reconnecting", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
		}
	}
}

func (r *Relay) listenOnce(ctx context.Context, notifyCh chan<- struct{}) error {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "LISTEN outbox"); err != nil {
		return err
	}
	for {
		if _, err := conn.Conn().WaitForNotification(ctx); err != nil {
			return err
		}
		select {
		case notifyCh <- struct{}{}:
		default:
		}
	}
}

func (r *Relay) drainUntilEmpty(ctx context.Context) {
	for {
		n, err := r.DrainOnce(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				r.logger.WarnContext(ctx, "outbox drain failed", "err", err)
			}
			return
		}
		if n < r.batchSize {
			return
		}
	}
}

type outboxRow struct {
	seq     int64
	eventID uuid.UUID
	subject string
	payload []byte
}

// DrainOnce publishes up to batchSize unpublished outbox rows atomically via SKIP LOCKED.
func (r *Relay) DrainOnce(ctx context.Context) (int, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT seq, event_id, subject, payload
		FROM outbox
		WHERE published_at IS NULL
		ORDER BY seq ASC
		FOR UPDATE SKIP LOCKED
		LIMIT $1`,
		r.batchSize,
	)
	if err != nil {
		return 0, err
	}

	var batch []outboxRow
	for rows.Next() {
		var item outboxRow
		if err := rows.Scan(&item.seq, &item.eventID, &item.subject, &item.payload); err != nil {
			rows.Close()
			return 0, err
		}
		batch = append(batch, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(batch) == 0 {
		return 0, nil
	}

	seqs := make([]int64, 0, len(batch))
	for _, item := range batch {
		msg := &nats.Msg{
			Subject: item.subject,
			Data:    item.payload,
			Header:  nats.Header{},
		}
		// Extract optional trace_context if injected by telemetry hook (Step 7+)
		var envCheck struct {
			TraceContext map[string]string `json:"trace_context"`
		}
		if json.Unmarshal(item.payload, &envCheck) == nil {
			for k, v := range envCheck.TraceContext {
				msg.Header.Set(k, v)
			}
		}
		if _, err := r.js.PublishMsg(ctx, msg, jetstream.WithMsgID(item.eventID.String())); err != nil {
			return 0, fmt.Errorf("publish %s (%s): %w", item.eventID, item.subject, err)
		}
		seqs = append(seqs, item.seq)
	}

	if _, err := tx.Exec(ctx, `
		UPDATE outbox
		SET published_at = now()
		WHERE seq = ANY($1)`,
		seqs,
	); err != nil {
		return 0, err
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return len(batch), nil
}
