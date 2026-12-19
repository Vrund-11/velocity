package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/smtp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go/jetstream"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/vrundupadhyay/payments/internal/notification/notifydb"
	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/natsx"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
)

const MaxDeliver = 5

type permanentErr struct{ err error }

func (p permanentErr) Error() string { return p.err.Error() }
func (p permanentErr) Unwrap() error { return p.err }

type AuthClient struct {
	baseURL    string
	httpClient *http.Client
}

func NewAuthClient(baseURL string) *AuthClient {
	return &AuthClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout:   3 * time.Second,
			Transport: otelhttp.NewTransport(http.DefaultTransport),
		},
	}
}

func (a *AuthClient) LookupEmail(ctx context.Context, userID uuid.UUID) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/internal/users/%s", a.baseURL, userID.String()), nil)
	if err != nil {
		return "", permanentErr{err}
	}
	resp, err := a.httpClient.Do(req)
	if err != nil {
		return "", err // transient HTTP/dial error
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnprocessableEntity {
		return "", permanentErr{fmt.Errorf("auth user %s not found (status %d)", userID, resp.StatusCode)}
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("auth lookup unexpected status %d", resp.StatusCode)
	}
	var body struct {
		Email string `json:"email"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("decode auth user: %w", err)
	}
	if body.Email == "" {
		return "", permanentErr{errors.New("user has empty email")}
	}
	return body.Email, nil
}

type MailSender interface {
	Send(to, subject, body string) error
}

type SMTPSender struct {
	addr string
	from string
}

func NewSMTPSender(addr, from string) *SMTPSender {
	if from == "" {
		from = "no-reply@velocity.local"
	}
	return &SMTPSender{addr: addr, from: from}
}

func (s *SMTPSender) Send(to, subject, body string) error {
	msg := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s\r\n", s.from, to, subject, body)
	return smtp.SendMail(s.addr, nil, s.from, []string{to}, []byte(msg))
}

type Worker struct {
	pool    *pgxpool.Pool
	queries *notifydb.Queries
	js      jetstream.JetStream
	auth    *AuthClient
	mailer  MailSender
	logger  *slog.Logger
}

func NewWorker(pool *pgxpool.Pool, js jetstream.JetStream, auth *AuthClient, mailer MailSender, logger *slog.Logger) *Worker {
	return &Worker{
		pool:    pool,
		queries: notifydb.New(pool),
		js:      js,
		auth:    auth,
		mailer:  mailer,
		logger:  logger,
	}
}

func (w *Worker) EnsureConsumers(ctx context.Context) (jetstream.Consumer, jetstream.Consumer, error) {
	cWallet, err := w.js.CreateOrUpdateConsumer(ctx, natsx.StreamWallet, jetstream.ConsumerConfig{
		Durable:       "notification-wallet",
		FilterSubject: "wallet.events.>",
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    MaxDeliver,
		AckWait:       15 * time.Second,
	})
	if err != nil {
		return nil, nil, err
	}
	cTransfer, err := w.js.CreateOrUpdateConsumer(ctx, natsx.StreamTransfer, jetstream.ConsumerConfig{
		Durable:       "notification-transfer",
		FilterSubject: "transfer.events.>",
		AckPolicy:     jetstream.AckExplicitPolicy,
		MaxDeliver:    MaxDeliver,
		AckWait:       15 * time.Second,
	})
	if err != nil {
		return nil, nil, err
	}
	return cWallet, cTransfer, nil
}

func (w *Worker) Run(ctx context.Context) error {
	cW, cT, err := w.EnsureConsumers(ctx)
	if err != nil {
		return err
	}
	errCh := make(chan error, 2)
	go func() { errCh <- w.consumeLoop(ctx, natsx.StreamWallet, cW) }()
	go func() { errCh <- w.consumeLoop(ctx, natsx.StreamTransfer, cT) }()

	select {
	case <-ctx.Done():
		return nil
	case err := <-errCh:
		return err
	}
}

func (w *Worker) consumeLoop(ctx context.Context, stream string, c jetstream.Consumer) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		msgs, err := c.Fetch(10, jetstream.FetchMaxWait(2*time.Second))
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			w.logger.WarnContext(ctx, "consumer fetch failed", "stream", stream, "err", err)
			time.Sleep(500 * time.Millisecond)
			continue
		}
		for msg := range msgs.Messages() {
			w.handleMsg(ctx, stream, msg)
		}
	}
}

func (w *Worker) handleMsg(ctx context.Context, stream string, msg jetstream.Msg) {
	meta, _ := msg.Metadata()
	var delivered uint64 = 1
	if meta != nil {
		delivered = meta.NumDelivered
	}

	msgCtx := telemetry.ExtractHeaders(ctx, msg.Headers())
	msgCtx, span := telemetry.Tracer("notification").Start(msgCtx, "notification.consume "+msg.Subject())
	defer span.End()

	err := w.ProcessPayload(msgCtx, msg.Subject(), msg.Data())
	if err == nil {
		_ = msg.Ack()
		return
	}
	span.RecordError(err)

	var pErr permanentErr
	if errors.As(err, &pErr) || delivered >= MaxDeliver {
		var evID pgtype.UUID
		var env events.Envelope
		if json.Unmarshal(msg.Data(), &env) == nil && env.ID != uuid.Nil {
			evID = pgtype.UUID{Bytes: env.ID, Valid: true}
		}
		payload := msg.Data()
		if !json.Valid(payload) {
			payload, _ = json.Marshal(map[string]string{"raw": string(payload)})
		}
		if _, dlqErr := w.queries.InsertDeadLetter(msgCtx, notifydb.InsertDeadLetterParams{
			Stream:  stream,
			Subject: msg.Subject(),
			EventID: evID,
			Payload: payload,
			Error:   err.Error(),
		}); dlqErr != nil {
			w.logger.ErrorContext(msgCtx, "failed to store dead letter", "err", dlqErr)
		}
		telemetry.RecordDeadLetter()
		w.logger.WarnContext(msgCtx, "routed poison/max-deliver event to dead_letters", "subject", msg.Subject(), "delivered", delivered, "err", err)
		_ = msg.Term()
		return
	}

	delay := time.Duration(300+rand.IntN(400)) * time.Millisecond
	_ = msg.NakWithDelay(delay)
}

func (w *Worker) ProcessPayload(ctx context.Context, subject string, raw []byte) error {
	var env events.Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return permanentErr{fmt.Errorf("invalid event json: %w", err)}
	}
	if env.ID == uuid.Nil {
		return permanentErr{errors.New("missing event id")}
	}

	type recipientMsg struct {
		userID  uuid.UUID
		subject string
		body    string
	}
	var targets []recipientMsg

	switch env.Type {
	case events.SubjectDepositCompleted:
		var d events.DepositCompletedData
		if err := json.Unmarshal(env.Data, &d); err != nil || d.UserID == uuid.Nil {
			return permanentErr{errors.New("invalid deposit event payload")}
		}
		targets = append(targets, recipientMsg{
			userID:  d.UserID,
			subject: fmt.Sprintf("Deposit received: %d %s", d.Amount, d.Currency),
			body:    fmt.Sprintf("Your deposit of %d minor units (%s) completed. New balance: %d.", d.Amount, d.Currency, d.Balance),
		})
	case events.SubjectTransferCompleted:
		var d events.TransferCompletedData
		if err := json.Unmarshal(env.Data, &d); err != nil || d.FromUserID == uuid.Nil {
			return permanentErr{errors.New("invalid transfer completed payload")}
		}
		targets = append(targets, recipientMsg{
			userID:  d.FromUserID,
			subject: fmt.Sprintf("Transfer sent: %d %s", d.Amount, d.Currency),
			body:    fmt.Sprintf("Your transfer %s of %d (%s) succeeded.", d.TransferID, d.Amount, d.Currency),
		})
		if d.ToUserID != uuid.Nil && d.ToUserID != d.FromUserID {
			targets = append(targets, recipientMsg{
				userID:  d.ToUserID,
				subject: fmt.Sprintf("Transfer received: %d %s", d.Amount, d.Currency),
				body:    fmt.Sprintf("You received %d (%s) from transfer %s.", d.Amount, d.Currency, d.TransferID),
			})
		}
	case events.SubjectTransferFailed:
		var d events.TransferFailedData
		if err := json.Unmarshal(env.Data, &d); err != nil || d.FromUserID == uuid.Nil {
			return permanentErr{errors.New("invalid transfer failed payload")}
		}
		targets = append(targets, recipientMsg{
			userID:  d.FromUserID,
			subject: fmt.Sprintf("Transfer failed: %d %s", d.Amount, d.Currency),
			body:    fmt.Sprintf("Transfer %s did not complete (%s). Reversed=%v.", d.TransferID, d.Reason, d.Reversed),
		})
	default:
		return permanentErr{fmt.Errorf("unknown event type %q", env.Type)}
	}

	tx, err := w.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := w.queries.WithTx(tx)

	// Deduplicate primary event_id claim inside DB tx before SMTP
	rows, err := q.ClaimNotification(ctx, notifydb.ClaimNotificationParams{
		EventID: env.ID,
		UserID:  targets[0].userID,
		Channel: "email",
	})
	if err != nil {
		return err
	}
	if rows == 0 {
		return tx.Commit(ctx) // Already delivered; skip SMTP cleanly
	}

	for _, t := range targets {
		email, err := w.auth.LookupEmail(ctx, t.userID)
		if err != nil {
			return err
		}
		if err := w.mailer.Send(email, t.subject, t.body); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (w *Worker) ReplayDeadLetters(ctx context.Context, limit int32) (int, error) {
	items, err := w.queries.ListDeadLetters(ctx, limit)
	if err != nil {
		return 0, err
	}
	replayed := 0
	for _, dl := range items {
		if err := w.ProcessPayload(ctx, dl.Subject, dl.Payload); err != nil {
			return replayed, fmt.Errorf("replay dead_letter id=%d: %w", dl.ID, err)
		}
		if err := w.queries.DeleteDeadLetter(ctx, dl.ID); err != nil {
			return replayed, err
		}
		replayed++
	}
	return replayed, nil
}
