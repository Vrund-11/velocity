package wallet

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/wallet/walletdb"
)

var ErrInsufficientFunds = apperr.Rule("insufficient_funds", "insufficient wallet balance")

type TransferResult struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	FromWalletID  uuid.UUID `json:"from_wallet_id"`
	ToWalletID    uuid.UUID `json:"to_wallet_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	Description   string    `json:"description"`
	CreatedAt     time.Time `json:"created_at"`
}

func (s *PGStore) Transfer(ctx context.Context, fromID, toID uuid.UUID, amount int64, description string) (TransferResult, error) {
	var out TransferResult

	runAttempt := func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)

		// Lock accounts in deterministic canonical UUID byte order to eliminate deadlocks.
		firstID, secondID := fromID, toID
		if bytes.Compare(toID[:], fromID[:]) < 0 {
			firstID, secondID = toID, fromID
		}

		a1, err := q.LockAccountForUpdate(ctx, firstID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("wallet_not_found", "wallet not found")
			}
			return err
		}
		a2, err := q.LockAccountForUpdate(ctx, secondID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("wallet_not_found", "wallet not found")
			}
			return err
		}

		fromAcc, toAcc := a1, a2
		if fromID == secondID {
			fromAcc, toAcc = a2, a1
		}

		if fromAcc.Kind != walletdb.AccountKindWallet || toAcc.Kind != walletdb.AccountKindWallet {
			return apperr.NotFound("wallet_not_found", "wallet not found")
		}
		if fromAcc.Currency != toAcc.Currency {
			return apperr.Rule("currency_mismatch", "source and destination wallet currencies must match")
		}

		bal, err := q.GetWalletBalance(ctx, fromAcc.ID)
		if err != nil {
			return err
		}
		if bal.Balance < amount {
			return ErrInsufficientFunds
		}

		createdTx, err := q.CreateTransaction(ctx, description)
		if err != nil {
			return err
		}

		if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
			TransactionID: createdTx.ID,
			AccountID:     fromAcc.ID,
			Direction:     walletdb.EntryDirectionDebit,
			Amount:        amount,
			Currency:      fromAcc.Currency,
		}); err != nil {
			return err
		}

		if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
			TransactionID: createdTx.ID,
			AccountID:     toAcc.ID,
			Direction:     walletdb.EntryDirectionCredit,
			Amount:        amount,
			Currency:      toAcc.Currency,
		}); err != nil {
			return err
		}

		out = TransferResult{
			TransactionID: createdTx.ID,
			FromWalletID:  fromAcc.ID,
			ToWalletID:    toAcc.ID,
			Amount:        amount,
			Currency:      fromAcc.Currency,
			Description:   description,
			CreatedAt:     createdTx.CreatedAt,
		}
		return nil
	}

	if existingTx, ok := idempotency.TxFromContext(ctx); ok {
		err := runAttempt(existingTx)
		if err != nil {
			idempotency.RecordRetryable(ctx, err)
			if _, isApp := apperr.As(err); isApp {
				return TransferResult{}, err
			}
			return TransferResult{}, apperr.Internal(err)
		}
		return out, nil
	}

	err := postgres.RetryTx(ctx, 5, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, runAttempt)
	})
	if err != nil {
		if _, isApp := apperr.As(err); isApp {
			return TransferResult{}, err
		}
		return TransferResult{}, apperr.Internal(err)
	}
	return out, nil
}

func (s *Service) Transfer(ctx context.Context, fromID, toID uuid.UUID, amount int64, description string) (TransferResult, error) {
	details := map[string]string{}
	if fromID == uuid.Nil {
		details["from_wallet_id"] = "from_wallet_id is required"
	}
	if toID == uuid.Nil {
		details["to_wallet_id"] = "to_wallet_id is required"
	}
	if amount <= 0 {
		details["amount"] = "amount must be positive integer cents"
	}
	if len(details) > 0 {
		return TransferResult{}, apperr.Validation("invalid transfer request", details)
	}
	if fromID == toID {
		return TransferResult{}, apperr.Rule("same_wallet", "cannot transfer to the same wallet")
	}
	description = strings.TrimSpace(description)
	if description == "" {
		description = "Wallet transfer"
	}
	return s.store.Transfer(ctx, fromID, toID, amount, description)
}
