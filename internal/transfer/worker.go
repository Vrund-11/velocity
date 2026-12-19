package transfer

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/outbox"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/transfer/transferdb"
)

type Worker struct {
	pool       *pgxpool.Pool
	queries    *transferdb.Queries
	holdClient walletv1.HoldServiceClient
	notifyCh   <-chan struct{}
	logger     *slog.Logger
}

func NewWorker(svc *Service, holdClient walletv1.HoldServiceClient, logger *slog.Logger) *Worker {
	return &Worker{
		pool:       svc.pool,
		queries:    svc.queries,
		holdClient: holdClient,
		notifyCh:   svc.notifyCh,
		logger:     logger,
	}
}

func (w *Worker) Run(ctx context.Context) error {
	ticker := time.NewTicker(150 * time.Millisecond)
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

// ProcessAvailable drains currently due saga transitions (helpful in deterministic tests too).
func (w *Worker) ProcessAvailable(ctx context.Context) int {
	count := 0
	for {
		if ctx.Err() != nil {
			return count
		}
		did, err := w.ProcessOne(ctx)
		if err != nil {
			if !errors.Is(err, context.Canceled) {
				w.logger.WarnContext(ctx, "saga worker step failed", "err", err)
			}
			return count
		}
		if !did {
			return count
		}
		count++
	}
}

func (w *Worker) ProcessOne(ctx context.Context) (bool, error) {
	t, err := w.queries.ClaimDueTransfer(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return false, err
	}

	spanCtx := telemetry.ExtractJSON(ctx, t.TraceContext)
	spanCtx, span := telemetry.Tracer("transfer.worker").Start(spanCtx, "saga."+t.State)
	defer span.End()

	switch t.State {
	case "pending":
		return true, w.stepHold(spanCtx, t)
	case "funds_held":
		return true, w.stepCapture(spanCtx, t)
	case "compensating":
		return true, w.stepRelease(spanCtx, t)
	default:
		return true, nil
	}
}

func isPermanentGRPC(err error) bool {
	c := status.Code(err)
	return c == codes.InvalidArgument || c == codes.NotFound || c == codes.FailedPrecondition || c == codes.AlreadyExists
}

func (w *Worker) stepHold(ctx context.Context, t transferdb.Transfer) error {
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := w.holdClient.Hold(callCtx, &walletv1.HoldRequest{
		HoldId:   t.ID.String(),
		WalletId: t.FromWalletID.String(),
		Amount:   t.Amount,
		Currency: t.Currency,
	})
	if err != nil {
		if isPermanentGRPC(err) {
			reason := status.Convert(err).Message()
			if err := postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
				q := w.queries.WithTx(tx)
				if _, err := q.AdvanceTransferState(ctx, transferdb.AdvanceTransferStateParams{
					ID:            t.ID,
					Version:       t.Version,
					State:         "failed",
					FailureReason: pgtype.Text{String: reason, Valid: true},
				}); err != nil {
					return err
				}
				if err := q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
					TransferID: t.ID, Step: "hold", Status: "failed", Error: pgtype.Text{String: reason, Valid: true},
				}); err != nil {
					return err
				}
				_, err := outbox.AppendEventTx(ctx, tx, events.SubjectTransferFailed, t.ID, events.TransferFailedData{
					TransferID: t.ID, FromUserID: t.UserID, FromWalletID: t.FromWalletID, ToWalletID: t.ToWalletID,
					Amount: t.Amount, Currency: t.Currency, Reason: reason, Reversed: false,
				})
				return err
			}); err != nil {
				return err
			}
			telemetry.RecordTransferFinished("failed")
			return nil
		}
		return w.reschedule(ctx, t, "hold", err)
	}

	return postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := w.queries.WithTx(tx)
		if _, err := q.AdvanceTransferState(ctx, transferdb.AdvanceTransferStateParams{
			ID: t.ID, Version: t.Version, State: "funds_held",
		}); err != nil {
			return err
		}
		return q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: t.ID, Step: "hold", Status: "succeeded",
		})
	})
}

func (w *Worker) stepCapture(ctx context.Context, t transferdb.Transfer) error {
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resp, err := w.holdClient.Capture(callCtx, &walletv1.CaptureRequest{
		HoldId:              t.ID.String(),
		DestinationWalletId: t.ToWalletID.String(),
	})
	if err != nil {
		if isPermanentGRPC(err) {
			reason := status.Convert(err).Message()
			return postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
				q := w.queries.WithTx(tx)
				if _, err := q.AdvanceTransferState(ctx, transferdb.AdvanceTransferStateParams{
					ID: t.ID, Version: t.Version, State: "compensating", FailureReason: pgtype.Text{String: reason, Valid: true},
				}); err != nil {
					return err
				}
				return q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
					TransferID: t.ID, Step: "capture", Status: "refused", Error: pgtype.Text{String: reason, Valid: true},
				})
			})
		}
		// Transient network error -> retry capture without releasing hold prematurely!
		return w.reschedule(ctx, t, "capture", err)
	}

	toUserID, _ := uuid.Parse(resp.GetDestinationOwnerId())
	if err := postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := w.queries.WithTx(tx)
		if _, err := q.AdvanceTransferState(ctx, transferdb.AdvanceTransferStateParams{
			ID: t.ID, Version: t.Version, State: "completed",
		}); err != nil {
			return err
		}
		if err := q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: t.ID, Step: "capture", Status: "succeeded",
		}); err != nil {
			return err
		}
		_, err := outbox.AppendEventTx(ctx, tx, events.SubjectTransferCompleted, t.ID, events.TransferCompletedData{
			TransferID: t.ID, FromUserID: t.UserID, ToUserID: toUserID,
			FromWalletID: t.FromWalletID, ToWalletID: t.ToWalletID,
			Amount: t.Amount, Currency: t.Currency,
		})
		return err
	}); err != nil {
		return err
	}
	telemetry.RecordTransferFinished("completed")
	return nil
}

func (w *Worker) stepRelease(ctx context.Context, t transferdb.Transfer) error {
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	_, err := w.holdClient.Release(callCtx, &walletv1.ReleaseRequest{HoldId: t.ID.String()})
	if err != nil {
		return w.reschedule(ctx, t, "release", err)
	}

	if err := postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := w.queries.WithTx(tx)
		if _, err := q.AdvanceTransferState(ctx, transferdb.AdvanceTransferStateParams{
			ID: t.ID, Version: t.Version, State: "reversed", FailureReason: t.FailureReason,
		}); err != nil {
			return err
		}
		if err := q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: t.ID, Step: "release", Status: "succeeded",
		}); err != nil {
			return err
		}
		_, err := outbox.AppendEventTx(ctx, tx, events.SubjectTransferFailed, t.ID, events.TransferFailedData{
			TransferID: t.ID, FromUserID: t.UserID, FromWalletID: t.FromWalletID, ToWalletID: t.ToWalletID,
			Amount: t.Amount, Currency: t.Currency, Reason: t.FailureReason.String, Reversed: true,
		})
		return err
	}); err != nil {
		return err
	}
	telemetry.RecordTransferFinished("reversed")
	return nil
}

func (w *Worker) reschedule(ctx context.Context, t transferdb.Transfer, stepName string, stepErr error) error {
	telemetry.RecordSagaRetry(stepName)
	nextAt := time.Now().UTC().Add(500 * time.Millisecond)
	return postgres.InTx(ctx, w.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := w.queries.WithTx(tx)
		if err := q.RescheduleTransfer(ctx, transferdb.RescheduleTransferParams{
			ID:            t.ID,
			Version:       t.Version,
			NextAttemptAt: nextAt,
			FailureReason: pgtype.Text{String: stepErr.Error(), Valid: true},
		}); err != nil {
			return err
		}
		return q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: t.ID, Step: stepName, Status: "retrying", Error: pgtype.Text{String: stepErr.Error(), Valid: true},
		})
	})
}
