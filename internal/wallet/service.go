package wallet

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/events"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
	"github.com/vrundupadhyay/payments/internal/platform/outbox"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/wallet/walletdb"
)

var supportedCurrencies = map[string]bool{
	"USD": true,
	"EUR": true,
	"GBP": true,
	"JPY": true,
}

type Wallet struct {
	ID        uuid.UUID `json:"id"`
	OwnerID   uuid.UUID `json:"owner_id"`
	Name      string    `json:"name"`
	Currency  string    `json:"currency"`
	CreatedAt time.Time `json:"created_at"`
}

type Balance struct {
	WalletID uuid.UUID `json:"wallet_id"`
	Currency string    `json:"currency"`
	Balance  int64     `json:"balance"`
}

type DepositResult struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	WalletID      uuid.UUID `json:"wallet_id"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	ReferenceID   string    `json:"reference_id"`
	Balance       int64     `json:"balance"`
}

type EntryItem struct {
	ID            int64     `json:"id"`
	TransactionID uuid.UUID `json:"transaction_id"`
	Direction     string    `json:"direction"`
	Amount        int64     `json:"amount"`
	Currency      string    `json:"currency"`
	CreatedAt     time.Time `json:"created_at"`
}

type EntriesPage struct {
	Entries    []EntryItem `json:"entries"`
	NextCursor string      `json:"next_cursor,omitempty"`
}

// Store abstracts persistence for unit-testing Service without Postgres.
type Store interface {
	CreateWallet(ctx context.Context, ownerID uuid.UUID, name, currency string) (Wallet, error)
	GetWallet(ctx context.Context, id uuid.UUID) (Wallet, error)
	GetBalance(ctx context.Context, walletID uuid.UUID) (Balance, error)
	Deposit(ctx context.Context, walletID uuid.UUID, amount int64, referenceID, description string) (DepositResult, error)
	Transfer(ctx context.Context, fromID, toID uuid.UUID, amount int64, description string) (TransferResult, error)
	ListEntries(ctx context.Context, walletID uuid.UUID, cursorID int64, limit int32) ([]EntryItem, error)
}

// PGStore implements Store backed by PostgreSQL + sqlc.
type PGStore struct {
	pool        *pgxpool.Pool
	reportsPool *pgxpool.Pool
	queries     *walletdb.Queries
}

func NewPGStore(pool *pgxpool.Pool) *PGStore {
	return &PGStore{pool: pool, queries: walletdb.New(pool)}
}

// WithReportsPool isolates heavy CSV statements and reconciliation scans onto a dedicated bulkhead pool.
func (s *PGStore) WithReportsPool(rp *pgxpool.Pool) *PGStore {
	s.reportsPool = rp
	return s
}

func (s *PGStore) reportsDB() *pgxpool.Pool {
	if s.reportsPool != nil {
		return s.reportsPool
	}
	return s.pool
}

func (s *PGStore) CreateWallet(ctx context.Context, ownerID uuid.UUID, name, currency string) (Wallet, error) {
	row, err := s.queries.CreateWalletAccount(ctx, walletdb.CreateWalletAccountParams{
		OwnerID:  ownerID,
		Name:     name,
		Currency: currency,
	})
	if err != nil {
		if postgres.IsSQLState(err, "23505") {
			return Wallet{}, apperr.Conflict("wallet_exists", "wallet already exists for owner and currency")
		}
		return Wallet{}, apperr.Internal(err)
	}
	return Wallet{
		ID:        row.ID,
		OwnerID:   uuid.UUID(row.OwnerID.Bytes),
		Name:      row.Name,
		Currency:  row.Currency,
		CreatedAt: row.CreatedAt,
	}, nil
}

func (s *PGStore) GetWallet(ctx context.Context, id uuid.UUID) (Wallet, error) {
	row, err := s.queries.GetWalletByID(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Wallet{}, apperr.NotFound("wallet_not_found", "wallet not found")
		}
		return Wallet{}, apperr.Internal(err)
	}
	return Wallet{
		ID:        row.ID,
		OwnerID:   uuid.UUID(row.OwnerID.Bytes),
		Name:      row.Name,
		Currency:  row.Currency,
		CreatedAt: row.CreatedAt,
	}, nil
}

func (s *PGStore) GetBalance(ctx context.Context, walletID uuid.UUID) (Balance, error) {
	row, err := s.queries.GetWalletBalance(ctx, walletID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Balance{}, apperr.NotFound("wallet_not_found", "wallet not found")
		}
		return Balance{}, apperr.Internal(err)
	}
	return Balance{
		WalletID: row.AccountID,
		Currency: row.Currency,
		Balance:  row.Balance,
	}, nil
}

func (s *PGStore) Deposit(ctx context.Context, walletID uuid.UUID, amount int64, referenceID, description string) (DepositResult, error) {
	var out DepositResult
	runAttempt := func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)

		w, err := q.GetWalletByID(ctx, walletID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("wallet_not_found", "wallet not found")
			}
			return err
		}

		settlement, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
			Name:     "settlement",
			Currency: w.Currency,
		})
		if err != nil {
			return fmt.Errorf("load settlement %s: %w", w.Currency, err)
		}

		txDesc := fmt.Sprintf("[ref:%s] %s", referenceID, strings.TrimSpace(description))
		createdTx, err := q.CreateTransaction(ctx, strings.TrimSpace(txDesc))
		if err != nil {
			return err
		}

		if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
			TransactionID: createdTx.ID,
			AccountID:     settlement.ID,
			Direction:     walletdb.EntryDirectionDebit,
			Amount:        amount,
			Currency:      w.Currency,
		}); err != nil {
			return err
		}

		if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
			TransactionID: createdTx.ID,
			AccountID:     w.ID,
			Direction:     walletdb.EntryDirectionCredit,
			Amount:        amount,
			Currency:      w.Currency,
		}); err != nil {
			return err
		}

		bal, err := q.GetWalletBalance(ctx, w.ID)
		if err != nil {
			return err
		}

		out = DepositResult{
			TransactionID: createdTx.ID,
			WalletID:      w.ID,
			Amount:        amount,
			Currency:      w.Currency,
			ReferenceID:   referenceID,
			Balance:       bal.Balance,
		}

		_, err = outbox.AppendEventTx(ctx, tx, events.SubjectDepositCompleted, w.ID, events.DepositCompletedData{
			TransactionID: createdTx.ID,
			WalletID:      w.ID,
			UserID:        uuid.UUID(w.OwnerID.Bytes),
			Amount:        amount,
			Currency:      w.Currency,
			ReferenceID:   referenceID,
			Balance:       bal.Balance,
		})
		if err != nil {
			return err
		}
		return nil
	}

	if existingTx, ok := idempotency.TxFromContext(ctx); ok {
		err := runAttempt(existingTx)
		if err != nil {
			idempotency.RecordRetryable(ctx, err)
			if _, isApp := apperr.As(err); isApp {
				return DepositResult{}, err
			}
			return DepositResult{}, apperr.Internal(err)
		}
		return out, nil
	}

	err := postgres.RetryTx(ctx, 5, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, runAttempt)
	})
	if err != nil {
		if _, isApp := apperr.As(err); isApp {
			return DepositResult{}, err
		}
		return DepositResult{}, apperr.Internal(err)
	}
	return out, nil
}

func (s *PGStore) ListEntries(ctx context.Context, walletID uuid.UUID, cursorID int64, limit int32) ([]EntryItem, error) {
	if _, err := s.GetWallet(ctx, walletID); err != nil {
		return nil, err
	}
	rows, err := s.queries.ListWalletEntriesKeyset(ctx, walletdb.ListWalletEntriesKeysetParams{
		AccountID: walletID,
		CursorID:  cursorID,
		Limit:     limit,
	})
	if err != nil {
		return nil, apperr.Internal(err)
	}
	out := make([]EntryItem, 0, len(rows))
	for _, r := range rows {
		out = append(out, EntryItem{
			ID:            r.ID,
			TransactionID: r.TransactionID,
			Direction:     string(r.Direction),
			Amount:        r.Amount,
			Currency:      r.Currency,
			CreatedAt:     r.CreatedAt,
		})
	}
	return out, nil
}

// Service validates domain inputs and coordinates wallet operations.
type Service struct {
	store Store
}

func NewService(store Store) *Service {
	return &Service{store: store}
}

func (s *Service) CreateWallet(ctx context.Context, ownerID uuid.UUID, name, currency string) (Wallet, error) {
	details := map[string]string{}
	if ownerID == uuid.Nil {
		details["owner_id"] = "owner_id is required"
	}
	name = strings.TrimSpace(name)
	if name == "" {
		details["name"] = "name is required"
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !supportedCurrencies[currency] {
		details["currency"] = "unsupported currency; allowed: USD, EUR, GBP, JPY"
	}
	if len(details) > 0 {
		return Wallet{}, apperr.Validation("invalid wallet request", details)
	}
	return s.store.CreateWallet(ctx, ownerID, name, currency)
}

func (s *Service) GetWallet(ctx context.Context, id uuid.UUID) (Wallet, error) {
	return s.store.GetWallet(ctx, id)
}

func (s *Service) GetBalance(ctx context.Context, id uuid.UUID) (Balance, error) {
	return s.store.GetBalance(ctx, id)
}

func (s *Service) Deposit(ctx context.Context, walletID uuid.UUID, amount int64, referenceID, description string) (DepositResult, error) {
	details := map[string]string{}
	if amount <= 0 {
		details["amount"] = "amount must be positive integer cents"
	}
	referenceID = strings.TrimSpace(referenceID)
	if referenceID == "" {
		details["reference_id"] = "reference_id is required"
	}
	if len(details) > 0 {
		return DepositResult{}, apperr.Validation("invalid deposit request", details)
	}
	if strings.TrimSpace(description) == "" {
		description = "Deposit"
	}
	return s.store.Deposit(ctx, walletID, amount, referenceID, description)
}

func (s *Service) ListEntries(ctx context.Context, walletID uuid.UUID, cursorStr string, limit int) (EntriesPage, error) {
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	cursorID, err := DecodeCursor(cursorStr)
	if err != nil {
		return EntriesPage{}, apperr.Validation("invalid cursor", map[string]string{"cursor": err.Error()})
	}
	items, err := s.store.ListEntries(ctx, walletID, cursorID, int32(limit+1))
	if err != nil {
		return EntriesPage{}, err
	}
	var next string
	if len(items) > limit {
		items = items[:limit]
		next = EncodeCursor(items[len(items)-1].ID)
	}
	return EntriesPage{Entries: items, NextCursor: next}, nil
}

func EncodeCursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(id, 10)))
}

func DecodeCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	if len(cursor) > 1024 {
		return 0, errors.New("cursor exceeds maximum length")
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, errors.New("cursor must be valid base64url")
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || id <= 0 {
		return 0, errors.New("cursor must encode a positive entry id")
	}
	return id, nil
}
