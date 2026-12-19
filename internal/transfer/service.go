package transfer

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/platform/telemetry"
	"github.com/vrundupadhyay/payments/internal/transfer/transferdb"
)

type TransferView struct {
	ID             uuid.UUID `json:"id"`
	UserID         uuid.UUID `json:"user_id"`
	FromWalletID   uuid.UUID `json:"from_wallet_id"`
	ToWalletID     uuid.UUID `json:"to_wallet_id"`
	Amount         int64     `json:"amount"`
	Currency       string    `json:"currency"`
	Description    string    `json:"description"`
	IdempotencyKey string    `json:"idempotency_key"`
	State          string    `json:"state"`
	FailureReason  string    `json:"failure_reason,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func toView(t transferdb.Transfer) TransferView {
	return TransferView{
		ID:             t.ID,
		UserID:         t.UserID,
		FromWalletID:   t.FromWalletID,
		ToWalletID:     t.ToWalletID,
		Amount:         t.Amount,
		Currency:       t.Currency,
		Description:    t.Description,
		IdempotencyKey: t.IdempotencyKey,
		State:          t.State,
		FailureReason:  t.FailureReason.String,
		CreatedAt:      t.CreatedAt,
		UpdatedAt:      t.UpdatedAt,
	}
}

type Service struct {
	pool         *pgxpool.Pool
	queries      *transferdb.Queries
	walletClient walletv1.WalletServiceClient
	notifyCh     chan struct{}
}

func NewService(pool *pgxpool.Pool, wc walletv1.WalletServiceClient) *Service {
	return &Service{
		pool:         pool,
		queries:      transferdb.New(pool),
		walletClient: wc,
		notifyCh:     make(chan struct{}, 1),
	}
}

func (s *Service) NotifyWorker() {
	select {
	case s.notifyCh <- struct{}{}:
	default:
	}
}

type CreateTransferInput struct {
	UserID         uuid.UUID
	FromWalletID   uuid.UUID
	ToWalletID     uuid.UUID
	Amount         int64
	Description    string
	IdempotencyKey string
}

func (s *Service) InitiateTransfer(ctx context.Context, in CreateTransferInput) (TransferView, bool, error) {
	if strings.TrimSpace(in.IdempotencyKey) == "" {
		return TransferView{}, false, apperr.BadRequest("missing_idempotency_key", "Idempotency-Key header is required")
	}
	details := map[string]string{}
	if in.FromWalletID == uuid.Nil {
		details["from_wallet_id"] = "valid UUID required"
	}
	if in.ToWalletID == uuid.Nil {
		details["to_wallet_id"] = "valid UUID required"
	}
	if in.Amount <= 0 {
		details["amount"] = "amount must be positive integer cents"
	}
	if len(details) > 0 {
		return TransferView{}, false, apperr.Validation("invalid transfer request", details)
	}
	if in.FromWalletID == in.ToWalletID {
		return TransferView{}, false, apperr.Rule("same_wallet", "cannot transfer to the same wallet")
	}

	// Verify sender wallet ownership via WalletService gRPC (raw Bearer forwarded on ctx).
	wResp, err := s.walletClient.GetWallet(ctx, &walletv1.GetWalletRequest{Id: in.FromWalletID.String()})
	if err != nil {
		return TransferView{}, false, grpcx.FromError(err)
	}
	currency := wResp.GetWallet().GetCurrency()
	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		desc = "Wallet transfer"
	}

	newID, err := uuid.NewV7()
	if err != nil {
		newID = uuid.New()
	}

	var out TransferView
	var replayed bool
	err = postgres.InTx(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		row, insErr := q.CreateTransfer(ctx, transferdb.CreateTransferParams{
			ID:             newID,
			UserID:         in.UserID,
			FromWalletID:   in.FromWalletID,
			ToWalletID:     in.ToWalletID,
			Amount:         in.Amount,
			Currency:       currency,
			Description:    desc,
			IdempotencyKey: in.IdempotencyKey,
			TraceContext:   telemetry.InjectJSON(ctx),
		})
		if insErr != nil {
			if !errors.Is(insErr, pgx.ErrNoRows) {
				return apperr.Internal(insErr)
			}
			existing, getErr := q.GetTransferByUserAndKey(ctx, transferdb.GetTransferByUserAndKeyParams{
				UserID:         in.UserID,
				IdempotencyKey: in.IdempotencyKey,
			})
			if getErr != nil {
				return apperr.Internal(getErr)
			}
			if existing.FromWalletID != in.FromWalletID || existing.ToWalletID != in.ToWalletID || existing.Amount != in.Amount {
				return apperr.Rule("idempotency_key_reused", "idempotency key already used with different transfer parameters")
			}
			replayed = true
			out = toView(existing)
			return nil
		}
		if err := q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: row.ID,
			Step:       "initiate",
			Status:     "pending",
			Error:      pgtype.Text{},
		}); err != nil {
			return apperr.Internal(err)
		}
		out = toView(row)
		return nil
	})
	if err != nil {
		return TransferView{}, false, err
	}
	if !replayed {
		s.NotifyWorker()
	}
	return out, replayed, nil
}

func (s *Service) GetTransfer(ctx context.Context, userID, transferID uuid.UUID) (TransferView, error) {
	row, err := s.queries.GetTransferByIDForUser(ctx, transferdb.GetTransferByIDForUserParams{
		ID:     transferID,
		UserID: userID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TransferView{}, apperr.NotFound("transfer_not_found", "transfer not found")
		}
		return TransferView{}, apperr.Internal(err)
	}
	return toView(row), nil
}

// ReviewTransfer transitions an in_review transfer to funds_held (approve) or compensating (reject).
func (s *Service) ReviewTransfer(ctx context.Context, userID, transferID uuid.UUID, approve bool, reason string) (TransferView, error) {
	targetState := "compensating"
	stepStatus := "rejected"
	var failReason pgtype.Text
	if approve {
		targetState = "funds_held"
		stepStatus = "approved"
	} else {
		if strings.TrimSpace(reason) == "" {
			reason = "rejected_by_reviewer"
		}
		failReason = pgtype.Text{String: reason, Valid: true}
	}

	var out TransferView
	err := postgres.InTx(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		cur, err := q.GetTransferByID(ctx, transferID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("transfer_not_found", "transfer not found")
			}
			return apperr.Internal(err)
		}
		if cur.State != "in_review" {
			return apperr.Conflict("invalid_state", "transfer is not in_review")
		}
		updated, err := q.TransitionReviewTransferByID(ctx, transferdb.TransitionReviewTransferByIDParams{
			ID:            transferID,
			State:         targetState,
			FailureReason: failReason,
		})
		if err != nil {
			return apperr.Conflict("invalid_state", "transfer review state changed concurrently")
		}
		if err := q.InsertTransferStep(ctx, transferdb.InsertTransferStepParams{
			TransferID: transferID,
			Step:       "review",
			Status:     stepStatus,
			Error:      failReason,
		}); err != nil {
			return apperr.Internal(err)
		}
		if err := q.InsertAuditLog(ctx, transferdb.InsertAuditLogParams{
			ActorID:  userID,
			Action:   "transfer." + stepStatus,
			TargetID: transferID,
			Metadata: []byte("{}"),
		}); err != nil {
			return apperr.Internal(err)
		}
		out = toView(updated)
		return nil
	})
	if err != nil {
		return TransferView{}, err
	}
	s.NotifyWorker()
	return out, nil
}
