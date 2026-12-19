package wallet

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/wallet/walletdb"
)

type HoldResult struct {
	HoldID             uuid.UUID
	Status             string
	TransactionID      uuid.UUID
	DestinationOwnerID uuid.UUID
}

func (s *PGStore) HoldFunds(ctx context.Context, holdID, walletID uuid.UUID, amount int64, currency string) (HoldResult, error) {
	if amount <= 0 {
		return HoldResult{}, apperr.Validation("invalid amount", map[string]string{"amount": "must be positive"})
	}
	var out HoldResult

	err := postgres.RetryTx(ctx, 5, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			q := s.queries.WithTx(tx)

			existing, err := q.GetHoldByIDForUpdate(ctx, holdID)
			if err == nil {
				if existing.WalletID == walletID && existing.Amount == amount && existing.Currency == currency {
					out = HoldResult{HoldID: existing.ID, Status: existing.Status}
					return nil
				}
				return apperr.Conflict("hold_conflict", "hold already exists with different parameters")
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return err
			}

			holdsAcc, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
				Name:     "holds",
				Currency: currency,
			})
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.Validation("unsupported currency", map[string]string{"currency": "unsupported currency"})
				}
				return err
			}

			// Canonical UUID order lock: [walletID, holdsAcc.ID]
			firstID, secondID := walletID, holdsAcc.ID
			if bytes.Compare(holdsAcc.ID[:], walletID[:]) < 0 {
				firstID, secondID = holdsAcc.ID, walletID
			}
			a1, err := q.LockAccountForUpdate(ctx, firstID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("wallet_not_found", "source wallet not found")
				}
				return err
			}
			a2, err := q.LockAccountForUpdate(ctx, secondID)
			if err != nil {
				return err
			}

			walletAcc := a1
			if walletID == secondID {
				walletAcc = a2
			}
			if walletAcc.Kind != walletdb.AccountKindWallet {
				return apperr.NotFound("wallet_not_found", "source wallet not found")
			}
			if walletAcc.Frozen {
				return apperr.Rule("wallet_frozen", "source wallet is frozen")
			}
			if walletAcc.Currency != currency {
				return apperr.Rule("currency_mismatch", "wallet currency does not match hold currency")
			}

			bal, err := q.GetWalletBalance(ctx, walletAcc.ID)
			if err != nil {
				return err
			}
			if bal.Balance < amount {
				return ErrInsufficientFunds
			}

			createdTx, err := q.CreateTransaction(ctx, fmt.Sprintf("hold:%s", holdID))
			if err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     walletAcc.ID,
				Direction:     walletdb.EntryDirectionDebit,
				Amount:        amount,
				Currency:      currency,
			}); err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     holdsAcc.ID,
				Direction:     walletdb.EntryDirectionCredit,
				Amount:        amount,
				Currency:      currency,
			}); err != nil {
				return err
			}

			h, err := q.CreateHold(ctx, walletdb.CreateHoldParams{
				ID:       holdID,
				WalletID: walletAcc.ID,
				Amount:   amount,
				Currency: currency,
			})
			if err != nil {
				return err
			}
			out = HoldResult{HoldID: h.ID, Status: h.Status, TransactionID: createdTx.ID}
			return nil
		})
	})
	if err != nil {
		if _, ok := apperr.As(err); ok {
			return HoldResult{}, err
		}
		return HoldResult{}, apperr.Internal(err)
	}
	return out, nil
}

func (s *PGStore) CaptureHold(ctx context.Context, holdID, destWalletID uuid.UUID) (HoldResult, error) {
	var out HoldResult

	err := postgres.RetryTx(ctx, 5, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			q := s.queries.WithTx(tx)

			h, err := q.GetHoldByIDForUpdate(ctx, holdID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("hold_not_found", "hold not found")
				}
				return err
			}
			if h.Status == "captured" {
				destW, _ := q.GetWalletByID(ctx, destWalletID)
				out = HoldResult{HoldID: h.ID, Status: h.Status, DestinationOwnerID: uuid.UUID(destW.OwnerID.Bytes)}
				return nil
			}
			if h.Status != "held" {
				return apperr.Rule("invalid_hold_state", "hold cannot be captured from state "+h.Status)
			}

			holdsAcc, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
				Name:     "holds",
				Currency: h.Currency,
			})
			if err != nil {
				return err
			}

			// Canonical UUID lock order: [holdsAcc.ID, destWalletID]
			firstID, secondID := holdsAcc.ID, destWalletID
			if bytes.Compare(destWalletID[:], holdsAcc.ID[:]) < 0 {
				firstID, secondID = destWalletID, holdsAcc.ID
			}
			a1, err := q.LockAccountForUpdate(ctx, firstID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("wallet_not_found", "destination wallet not found")
				}
				return err
			}
			a2, err := q.LockAccountForUpdate(ctx, secondID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("wallet_not_found", "destination wallet not found")
				}
				return err
			}
			destAcc := a1
			if destWalletID == secondID {
				destAcc = a2
			}
			if destAcc.Kind != walletdb.AccountKindWallet {
				return apperr.NotFound("wallet_not_found", "destination wallet not found")
			}
			if destAcc.Frozen {
				return apperr.Rule("destination_frozen", "destination wallet is frozen")
			}
			if destAcc.Currency != h.Currency {
				return apperr.Rule("currency_mismatch", "destination wallet currency mismatch")
			}

			createdTx, err := q.CreateTransaction(ctx, fmt.Sprintf("capture:%s", holdID))
			if err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     holdsAcc.ID,
				Direction:     walletdb.EntryDirectionDebit,
				Amount:        h.Amount,
				Currency:      h.Currency,
			}); err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     destAcc.ID,
				Direction:     walletdb.EntryDirectionCredit,
				Amount:        h.Amount,
				Currency:      h.Currency,
			}); err != nil {
				return err
			}

			updated, err := q.MarkHoldCaptured(ctx, h.ID)
			if err != nil {
				return err
			}
			out = HoldResult{
				HoldID:             updated.ID,
				Status:             updated.Status,
				TransactionID:      createdTx.ID,
				DestinationOwnerID: uuid.UUID(destAcc.OwnerID.Bytes),
			}
			return nil
		})
	})
	if err != nil {
		if _, ok := apperr.As(err); ok {
			return HoldResult{}, err
		}
		return HoldResult{}, apperr.Internal(err)
	}
	return out, nil
}

func (s *PGStore) ReleaseHold(ctx context.Context, holdID uuid.UUID) (HoldResult, error) {
	var out HoldResult

	err := postgres.RetryTx(ctx, 5, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
			q := s.queries.WithTx(tx)

			h, err := q.GetHoldByIDForUpdate(ctx, holdID)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("hold_not_found", "hold not found")
				}
				return err
			}
			if h.Status == "released" {
				out = HoldResult{HoldID: h.ID, Status: h.Status}
				return nil
			}
			if h.Status != "held" {
				return apperr.Rule("invalid_hold_state", "hold cannot be released from state "+h.Status)
			}

			holdsAcc, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
				Name:     "holds",
				Currency: h.Currency,
			})
			if err != nil {
				return err
			}

			firstID, secondID := holdsAcc.ID, h.WalletID
			if bytes.Compare(h.WalletID[:], holdsAcc.ID[:]) < 0 {
				firstID, secondID = h.WalletID, holdsAcc.ID
			}
			if _, err := q.LockAccountForUpdate(ctx, firstID); err != nil {
				return err
			}
			if _, err := q.LockAccountForUpdate(ctx, secondID); err != nil {
				return err
			}

			createdTx, err := q.CreateTransaction(ctx, fmt.Sprintf("release:%s", holdID))
			if err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     holdsAcc.ID,
				Direction:     walletdb.EntryDirectionDebit,
				Amount:        h.Amount,
				Currency:      h.Currency,
			}); err != nil {
				return err
			}
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: createdTx.ID,
				AccountID:     h.WalletID,
				Direction:     walletdb.EntryDirectionCredit,
				Amount:        h.Amount,
				Currency:      h.Currency,
			}); err != nil {
				return err
			}

			updated, err := q.MarkHoldReleased(ctx, h.ID)
			if err != nil {
				return err
			}
			out = HoldResult{HoldID: updated.ID, Status: updated.Status, TransactionID: createdTx.ID}
			return nil
		})
	})
	if err != nil {
		if _, ok := apperr.As(err); ok {
			return HoldResult{}, err
		}
		return HoldResult{}, apperr.Internal(err)
	}
	return out, nil
}

// HoldGRPCServer exposes HoldService over gRPC.
type HoldGRPCServer struct {
	walletv1.UnimplementedHoldServiceServer
	store *PGStore
}

func NewHoldGRPCServer(store *PGStore) *HoldGRPCServer {
	return &HoldGRPCServer{store: store}
}

func (s *HoldGRPCServer) Hold(ctx context.Context, req *walletv1.HoldRequest) (*walletv1.HoldResponse, error) {
	holdID, err1 := uuid.Parse(req.GetHoldId())
	walletID, err2 := uuid.Parse(req.GetWalletId())
	if err1 != nil || err2 != nil {
		return nil, apperr.Validation("invalid hold ids", map[string]string{"id": "valid UUIDs required"})
	}
	res, err := s.store.HoldFunds(ctx, holdID, walletID, req.GetAmount(), req.GetCurrency())
	if err != nil {
		return nil, err
	}
	return &walletv1.HoldResponse{HoldId: res.HoldID.String(), Status: res.Status}, nil
}

func (s *HoldGRPCServer) Capture(ctx context.Context, req *walletv1.CaptureRequest) (*walletv1.CaptureResponse, error) {
	holdID, err1 := uuid.Parse(req.GetHoldId())
	destID, err2 := uuid.Parse(req.GetDestinationWalletId())
	if err1 != nil || err2 != nil {
		return nil, apperr.Validation("invalid capture ids", map[string]string{"id": "valid UUIDs required"})
	}
	res, err := s.store.CaptureHold(ctx, holdID, destID)
	if err != nil {
		return nil, err
	}
	return &walletv1.CaptureResponse{
		HoldId:             res.HoldID.String(),
		Status:             res.Status,
		TransactionId:      res.TransactionID.String(),
		DestinationOwnerId: res.DestinationOwnerID.String(),
	}, nil
}

func (s *HoldGRPCServer) Release(ctx context.Context, req *walletv1.ReleaseRequest) (*walletv1.ReleaseResponse, error) {
	holdID, err := uuid.Parse(req.GetHoldId())
	if err != nil {
		return nil, apperr.Validation("invalid hold_id", map[string]string{"hold_id": "must be valid UUID"})
	}
	res, err := s.store.ReleaseHold(ctx, holdID)
	if err != nil {
		return nil, err
	}
	return &walletv1.ReleaseResponse{
		HoldId:        res.HoldID.String(),
		Status:        res.Status,
		TransactionId: res.TransactionID.String(),
	}, nil
}
