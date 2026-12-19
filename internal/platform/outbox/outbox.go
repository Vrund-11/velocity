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
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

// AppendEventTx writes an event into the local service's outbox inside tx, persisting trace context.
func AppendEventTx(ctx context.Context, tx pgx.Tx, eventType string, aggregateID uuid.UUID, data any) (events.Envelope, error) {
	env, _, err := events.NewEnvelope(eventType, aggregateID, data)
	if err != nil {
		return events.Envelope{}, err
	}
	tc := telemetry.InjectMap(ctx)
	env.TraceContext = tc
	payload, err := json.Marshal(env)
	if err != nil {
		return events.Envelope{}, err
	}
	var tcJSON []byte
	if len(tc) > 0 {
		tcJSON, _ = json.Marshal(tc)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox (event_id, subject, payload, trace_context)
		VALUES ($1, $2, $3, $4)`,
		env.ID, eventType, payload, tcJSON,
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
	service      string
	pollInterval time.Duration
	batchSize    int
}

func NewRelay(pool *pgxpool.Pool, js jetstream.JetStream, logger *slog.Logger, service ...string) *Relay {
	svc := "unknown"
	if len(service) > 0 && service[0] != "" {
		svc = service[0]
	}
	return &Relay{
		pool:         pool,
		js:           js,
		logger:       logger,
		service:      svc,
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
	seq          int64
	eventID      uuid.UUID
	subject      string
	payload      []byte
	traceContext []byte
}

func (r *Relay) updateLagMetric(ctx context.Context) {
	var pending int
	var oldestAge float64
	if err := r.pool.QueryRow(ctx, `
		SELECT COUNT(*)::int,
		       COALESCE(EXTRACT(EPOCH FROM now() - MIN(created_at)), 0)::float8
		FROM outbox
		WHERE published_at IS NULL`).Scan(&pending, &oldestAge); err == nil {
		telemetry.RecordOutboxLag(r.service, pending, oldestAge)
	}
}

// DrainOnce publishes up to batchSize unpublished outbox rows atomically via SKIP LOCKED.
func (r *Relay) DrainOnce(ctx context.Context) (int, error) {
	defer r.updateLagMetric(ctx)

	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT seq, event_id, subject, payload, trace_context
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
		if err := rows.Scan(&item.seq, &item.eventID, &item.subject, &item.payload, &item.traceContext); err != nil {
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
		msgCtx := telemetry.ExtractJSON(ctx, item.traceContext)
		if len(item.traceContext) == 0 {
			var envCheck struct {
				TraceContext map[string]string `json:"trace_context"`
			}
			if json.Unmarshal(item.payload, &envCheck) == nil && len(envCheck.TraceContext) > 0 {
				msgCtx = telemetry.ExtractMap(ctx, envCheck.TraceContext)
			}
		}
		pubCtx, pubSpan := telemetry.Tracer("outbox").Start(msgCtx, "outbox.publish "+item.subject)
		telemetry.InjectHeaders(pubCtx, msg.Header)
		_, pubErr := r.js.PublishMsg(pubCtx, msg, jetstream.WithMsgID(item.eventID.String()))
		pubSpan.End()
		if pubErr != nil {
			return 0, fmt.Errorf("publish %s (%s): %w", item.eventID, item.subject, pubErr)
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
