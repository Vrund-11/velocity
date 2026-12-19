package webhook

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	mrand "math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/webhook/webhookdb"
)

const maxAttempts = 12 // Exponential backoff up to ~27h before marking dead

type Worker struct {
	pool         *pgxpool.Pool
	queries      *webhookdb.Queries
	js           jetstream.JetStream
	client       *http.Client
	requireHTTPS bool
	notifyCh     chan struct{}
	logger       *slog.Logger
}

func NewWorker(pool *pgxpool.Pool, js jetstream.JetStream, requireHTTPS bool, logger *slog.Logger) *Worker {
	return &Worker{
		pool:         pool,
		queries:      webhookdb.New(pool),
		js:           js,
		client:       NewSSRFSafeClient(requireHTTPS),
		requireHTTPS: requireHTTPS,
		notifyCh:     make(chan struct{}, 1),
		logger:       logger,
	}
}

func (w *Worker) Wake() {
	select {
	case w.notifyCh <- struct{}{}:
	default:
	}
}

func (w *Worker) RegisterRoutes(mux *http.ServeMux, verifier *authn.Verifier) {
	authMW := authn.HTTPMiddleware(verifier, w.logger)
	mux.Handle("POST /v1/webhooks", authMW(http.HandlerFunc(w.createEndpoint)))
	mux.Handle("GET /v1/webhooks/{id}/deliveries", authMW(http.HandlerFunc(w.listDeliveries)))
	mux.Handle("POST /v1/webhooks/deliveries/{id}/replay", authMW(http.HandlerFunc(w.replayDelivery)))
}

func (w *Worker) createEndpoint(wr http.ResponseWriter, r *http.Request) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(wr, r, w.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	var req struct {
		URL    string   `json:"url"`
		Events []string `json:"events"`
	}
	if err := httpx.DecodeJSON(wr, r, &req); err != nil {
		httpx.Error(wr, r, w.logger, err)
		return
	}
	req.URL = strings.TrimSpace(req.URL)
	if err := ValidateTargetURL(req.URL, w.requireHTTPS); err != nil {
		httpx.Error(wr, r, w.logger, apperr.Validation("invalid webhook url", map[string]string{"url": err.Error()}))
		return
	}
	if len(req.Events) == 0 {
		httpx.Error(wr, r, w.logger, apperr.Validation("events required", map[string]string{"events": "at least one event type required"}))
		return
	}

	var secBytes [24]byte
	_, _ = rand.Read(secBytes[:])
	secret := "whsec_" + hex.EncodeToString(secBytes[:])
	id, _ := uuid.NewV7()
	if id == uuid.Nil {
		id = uuid.New()
	}
	ep, err := w.queries.CreateWebhookEndpoint(r.Context(), webhookdb.CreateWebhookEndpointParams{
		ID:     id,
		UserID: caller.UserID,
		Url:    req.URL,
		Secret: secret,
		Events: req.Events,
	})
	if err != nil {
		httpx.Error(wr, r, w.logger, apperr.Internal(err))
		return
	}
	httpx.WriteJSON(wr, http.StatusCreated, ep)
}

func (w *Worker) listDeliveries(wr http.ResponseWriter, r *http.Request) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(wr, r, w.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(wr, r, w.logger, apperr.Validation("invalid id", map[string]string{"id": "must be valid UUID"}))
		return
	}
	if _, err := w.queries.GetWebhookEndpointByIDForUser(r.Context(), webhookdb.GetWebhookEndpointByIDForUserParams{
		ID: id, UserID: caller.UserID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.Error(wr, r, w.logger, apperr.NotFound("webhook_not_found", "webhook endpoint not found"))
			return
		}
		httpx.Error(wr, r, w.logger, apperr.Internal(err))
		return
	}
	rows, err := w.queries.ListDeliveriesByEndpoint(r.Context(), webhookdb.ListDeliveriesByEndpointParams{
		EndpointID: id, UserID: caller.UserID,
	})
	if err != nil {
		httpx.Error(wr, r, w.logger, apperr.Internal(err))
		return
	}
	if rows == nil {
		rows = []webhookdb.WebhookDelivery{}
	}
	httpx.WriteJSON(wr, http.StatusOK, map[string]any{"deliveries": rows})
}

func (w *Worker) replayDelivery(wr http.ResponseWriter, r *http.Request) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(wr, r, w.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(wr, r, w.logger, apperr.Validation("invalid id", map[string]string{"id": "must be valid UUID"}))
		return
	}
	row, err := w.queries.ReplayDeliveryForUser(r.Context(), webhookdb.ReplayDeliveryForUserParams{
		ID: id, UserID: caller.UserID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			httpx.Error(wr, r, w.logger, apperr.NotFound("delivery_not_found", "webhook delivery not found"))
			return
		}
		httpx.Error(wr, r, w.logger, apperr.Internal(err))
		return
	}
	w.Wake()
	httpx.WriteJSON(wr, http.StatusAccepted, row)
}

func (w *Worker) EnsureConsumers(ctx context.Context) (jetstream.Consumer, jetstream.Consumer, error) {
	cWallet, err := w.js.CreateOrUpdateConsumer(ctx, natsx.StreamWallet, jetstream.ConsumerConfig{
		Durable:       "webhook-wallet",
		FilterSubject: "wallet.events.>",
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    5,
		AckWait:       15 * time.Second,
	})
	if err != nil {
		return nil, nil, err
	}
	cTransfer, err := w.js.CreateOrUpdateConsumer(ctx, natsx.StreamTransfer, jetstream.ConsumerConfig{
		Durable:       "webhook-transfer",
		FilterSubject: "transfer.events.>",
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    5,
		AckWait:       15 * time.Second,
	})
	if err != nil {
		return nil, nil, err
	}
	return cWallet, cTransfer, nil
}

func (w *Worker) Run(ctx context.Context) error {
	if w.js != nil {
		cW, cT, err := w.EnsureConsumers(ctx)
		if err != nil {
			return err
		}
		go w.consumeLoop(ctx, cW)
		go w.consumeLoop(ctx, cT)
	}

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		w.ProcessAvailable(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-w.notifyCh:
		case <-ticker.C:
		}
	}
}

func (w *Worker) consumeLoop(ctx context.Context, c jetstream.Consumer) {
	for {
		if ctx.Err() != nil {
			return
		}
		msgs, err := c.Fetch(10, jetstream.FetchMaxWait(2*time.Second))
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			time.Sleep(500 * time.Millisecond)
			continue
		}
		for msg := range msgs.Messages() {
			msgCtx := telemetry.ExtractHeaders(ctx, msg.Headers())
			msgCtx, span := telemetry.Tracer("webhook").Start(msgCtx, "webhook.enqueue "+msg.Subject())
			if err := w.EnqueueFromEvent(msgCtx, msg.Data()); err != nil {
				span.RecordError(err)
				_ = msg.NakWithDelay(500 * time.Millisecond)
			} else {
				_ = msg.Ack()
			}
			span.End()
		}
	}
}

// EnqueueFromEvent resolves affected user_ids, fans out matching webhook_deliveries rows, and wakes delivery.
func (w *Worker) EnqueueFromEvent(ctx context.Context, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil // skip malformed payloads cleanly
	}
	var users []uuid.UUID
	switch env.Type {
	case events.SubjectDepositCompleted:
		var d events.DepositCompletedData
		if json.Unmarshal(env.Data, &d) == nil && d.UserID != uuid.Nil {
			users = append(users, d.UserID)
		}
	case events.SubjectTransferCompleted:
		var d events.TransferCompletedData
		if json.Unmarshal(env.Data, &d) == nil {
			if d.FromUserID != uuid.Nil {
				users = append(users, d.FromUserID)
			}
			if d.ToUserID != uuid.Nil && d.ToUserID != d.FromUserID {
				users = append(users, d.ToUserID)
			}
		}
	case events.SubjectTransferFailed:
		var d events.TransferFailedData
		if json.Unmarshal(env.Data, &d) == nil && d.FromUserID != uuid.Nil {
			users = append(users, d.FromUserID)
		}
	}

	inserted := false
	for _, uid := range users {
		eps, err := w.queries.ListEnabledEndpointsForUserEvent(ctx, webhookdb.ListEnabledEndpointsForUserEventParams{
			UserID:    uid,
			EventType: env.Type,
		})
		if err != nil {
			return err
		}
		for _, ep := range eps {
			dID, _ := uuid.NewV7()
			if dID == uuid.Nil {
				dID = uuid.New()
			}
			if err := w.queries.InsertWebhookDelivery(ctx, webhookdb.InsertWebhookDeliveryParams{
				ID:         dID,
				EndpointID: ep.ID,
				EventID:    env.ID,
				EventType:  env.Type,
				Payload:    raw,
			}); err != nil {
				return err
			}
			inserted = true
		}
	}
	if inserted {
		w.Wake()
	}
	return nil
}

func (w *Worker) ProcessAvailable(ctx context.Context) int {
	n := 0
	for {
		if ctx.Err() != nil {
			return n
		}
		did, err := w.ProcessOne(ctx)
		if err != nil || !did {
			return n
		}
		n++
	}
}

func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	d, err := w.queries.ClaimDueDelivery(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	ep, err := w.queries.GetEndpointByID(ctx, d.EndpointID)
	if err != nil {
		return true, err
	}
	statusCode, sendErr := w.DeliverOnce(ctx, ep, d)
	if sendErr == nil {
		_ = w.queries.MarkDeliveryDelivered(ctx, webhookdb.MarkDeliveryDeliveredParams{
			ID:         d.ID,
			LastStatus: pgtype.Int4{Int32: int32(statusCode), Valid: statusCode > 0},
		})
		return true, nil
	}

	nextStatus := "pending"
	if d.Attempts+1 >= maxAttempts {
		nextStatus = "dead"
	}
	shift := min(int(d.Attempts), 12)
	backoff := min(time.Duration(1<<shift)*2*time.Second, 4*time.Hour)
	jitter := time.Duration(mrand.IntN(1000)) * time.Millisecond
	nextAt := time.Now().UTC().Add(backoff + jitter)

	_ = w.queries.MarkDeliveryRetry(ctx, webhookdb.MarkDeliveryRetryParams{
		ID:            d.ID,
		Status:        nextStatus,
		NextAttemptAt: nextAt,
		LastStatus:    pgtype.Int4{Int32: int32(statusCode), Valid: statusCode > 0},
		LastError:     pgtype.Text{String: sendErr.Error(), Valid: true},
	})
	return true, nil
}

// DeliverOnce validates URL, signs body, and sends over the SSRF-hardened HTTP client.
func (w *Worker) DeliverOnce(ctx context.Context, ep webhookdb.WebhookEndpoint, d webhookdb.WebhookDelivery) (int, error) {
	if err := ValidateTargetURL(ep.Url, w.requireHTTPS); err != nil {
		return 0, err
	}
	ts := time.Now().UTC().Unix()
	msgID := d.EventID.String()
	sig := Sign(ep.Secret, msgID, ts, d.Payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Url, bytes.NewReader(d.Payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("webhook-id", msgID)
	req.Header.Set("webhook-timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("webhook-signature", sig)

	resp, err := w.client.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp.StatusCode, nil
	}
	return resp.StatusCode, fmt.Errorf("webhook target returned HTTP %d", resp.StatusCode)
}
