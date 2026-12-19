package wallet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/vrundupadhyay/payments/internal/fx"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
	"github.com/vrundupadhyay/payments/internal/wallet/walletdb"
)

const DefaultFXFeeBps int32 = 50 // 0.50%

type FXQuote struct {
	QuoteID         uuid.UUID `json:"quote_id"`
	FromCurrency    string    `json:"from_currency"`
	ToCurrency      string    `json:"to_currency"`
	SourceAmount    int64     `json:"source_amount"`
	FeeAmount       int64     `json:"fee_amount"`
	NetSourceAmount int64     `json:"net_source_amount"`
	TargetAmount    int64     `json:"target_amount"`
	RateScaled      int64     `json:"rate_scaled"`
	FeeBps          int32     `json:"fee_bps"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type FXConvertResult struct {
	TransactionID uuid.UUID `json:"transaction_id"`
	QuoteID       uuid.UUID `json:"quote_id"`
	FromWalletID  uuid.UUID `json:"from_wallet_id"`
	ToWalletID    uuid.UUID `json:"to_wallet_id"`
	SourceAmount  int64     `json:"source_amount"`
	FeeAmount     int64     `json:"fee_amount"`
	TargetAmount  int64     `json:"target_amount"`
	FromCurrency  string    `json:"from_currency"`
	ToCurrency    string    `json:"to_currency"`
}

func (s *PGStore) CreateFXQuote(ctx context.Context, userID uuid.UUID, fromCur, toCur string, amount int64) (FXQuote, error) {
	if _, ok := fx.CurrencyScale(fromCur); !ok {
		return FXQuote{}, apperr.Validation("unsupported from_currency", map[string]string{"from_currency": "must be USD, EUR, GBP, or JPY"})
	}
	if _, ok := fx.CurrencyScale(toCur); !ok {
		return FXQuote{}, apperr.Validation("unsupported to_currency", map[string]string{"to_currency": "must be USD, EUR, GBP, or JPY"})
	}
	if fromCur == toCur {
		return FXQuote{}, apperr.Rule("same_currency", "source and target currencies must differ")
	}
	rateRow, err := s.queries.GetFXRate(ctx, walletdb.GetFXRateParams{
		BaseCurrency:  fromCur,
		QuoteCurrency: toCur,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return FXQuote{}, apperr.NotFound("rate_not_found", "fx rate not available for currency pair")
		}
		return FXQuote{}, err
	}

	calc, err := fx.QuoteMath(amount, fromCur, toCur, rateRow.RateScaled, DefaultFXFeeBps)
	if err != nil {
		return FXQuote{}, apperr.Validation("invalid fx amount", map[string]string{"amount": err.Error()})
	}

	qID, _ := uuid.NewV7()
	if qID == uuid.Nil {
		qID = uuid.New()
	}
	qRow, err := s.queries.CreateFXQuote(ctx, walletdb.CreateFXQuoteParams{
		ID:           qID,
		UserID:       userID,
		FromCurrency: fromCur,
		ToCurrency:   toCur,
		RateScaled:   rateRow.RateScaled,
		FeeBps:       DefaultFXFeeBps,
	})
	if err != nil {
		return FXQuote{}, err
	}

	return FXQuote{
		QuoteID:         qRow.ID,
		FromCurrency:    qRow.FromCurrency,
		ToCurrency:      qRow.ToCurrency,
		SourceAmount:    calc.SourceAmount,
		FeeAmount:       calc.FeeAmount,
		NetSourceAmount: calc.NetSourceAmount,
		TargetAmount:    calc.TargetAmount,
		RateScaled:      qRow.RateScaled,
		FeeBps:          qRow.FeeBps,
		ExpiresAt:       qRow.ExpiresAt,
	}, nil
}

// ConvertFX settles a locked FX quote using 4 conversion entries (bridged via house_fx) + 2 fee entries.
func (s *PGStore) ConvertFX(ctx context.Context, callerID, quoteID, fromWalletID, toWalletID uuid.UUID, amount int64) (FXConvertResult, error) {
	if fromWalletID == toWalletID {
		return FXConvertResult{}, apperr.Rule("same_wallet", "from_wallet_id and to_wallet_id must differ")
	}

	var out FXConvertResult
	runAttempt := func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)

		quote, err := q.GetFXQuoteForUpdate(ctx, quoteID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("quote_not_found", "fx quote not found")
			}
			return err
		}
		if quote.UserID != callerID {
			return apperr.NotFound("quote_not_found", "fx quote not found")
		}
		if quote.UsedAt.Valid {
			return apperr.Conflict("quote_used", "fx quote already consumed")
		}
		if !quote.ValidNow {
			return apperr.Rule("quote_expired", "fx quote has expired")
		}
		calc, err := fx.QuoteMath(amount, quote.FromCurrency, quote.ToCurrency, quote.RateScaled, quote.FeeBps)
		if err != nil {
			return apperr.Validation("invalid amount", map[string]string{"amount": err.Error()})
		}
		if err := q.MarkFXQuoteUsed(ctx, quoteID); err != nil {
			return err
		}

		houseFrom, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
			Name: "house_fx", Currency: quote.FromCurrency,
		})
		if err != nil {
			return err
		}
		houseTo, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
			Name: "house_fx", Currency: quote.ToCurrency,
		})
		if err != nil {
			return err
		}
		feesFrom, err := q.GetSystemAccountByNameCurrency(ctx, walletdb.GetSystemAccountByNameCurrencyParams{
			Name: "fees", Currency: quote.FromCurrency,
		})
		if err != nil {
			return err
		}

		// Lock all 5 participating accounts in deterministic canonical UUID order to prevent deadlocks.
		lockIDs := []uuid.UUID{fromWalletID, toWalletID, houseFrom.ID, houseTo.ID, feesFrom.ID}
		slices.SortFunc(lockIDs, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
		locked := make(map[uuid.UUID]walletdb.LockAccountForUpdateRow, len(lockIDs))
		for i, id := range lockIDs {
			if i > 0 && id == lockIDs[i-1] {
				continue
			}
			acc, err := q.LockAccountForUpdate(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return apperr.NotFound("wallet_not_found", "wallet not found")
				}
				return err
			}
			locked[id] = acc
		}

		fromAcc := locked[fromWalletID]
		toAcc := locked[toWalletID]
		if fromAcc.Kind != walletdb.AccountKindWallet || !fromAcc.OwnerID.Valid || fromAcc.OwnerID.Bytes != callerID {
			return apperr.NotFound("wallet_not_found", "source wallet not found")
		}
		if toAcc.Kind != walletdb.AccountKindWallet || !toAcc.OwnerID.Valid || toAcc.OwnerID.Bytes != callerID {
			return apperr.NotFound("wallet_not_found", "destination wallet not found")
		}
		if fromAcc.Currency != quote.FromCurrency || toAcc.Currency != quote.ToCurrency {
			return apperr.Rule("currency_mismatch", "wallet currencies do not match quote")
		}
		if fromAcc.Frozen || toAcc.Frozen {
			return apperr.Rule("account_frozen", "frozen wallet cannot participate in fx conversion")
		}

		balRow, err := q.GetWalletBalance(ctx, fromWalletID)
		if err != nil {
			return err
		}
		if balRow.Balance < calc.SourceAmount {
			return ErrInsufficientFunds
		}

		txRow, err := q.CreateTransaction(ctx, "FX "+quote.FromCurrency+"->"+quote.ToCurrency)
		if err != nil {
			return err
		}

		type leg struct {
			accID uuid.UUID
			dir   walletdb.EntryDirection
			amt   int64
			cur   string
		}
		legs := []leg{
			// 1-2: Source conversion leg (user -> house_fx in source currency)
			{fromWalletID, walletdb.EntryDirectionDebit, calc.NetSourceAmount, quote.FromCurrency},
			{houseFrom.ID, walletdb.EntryDirectionCredit, calc.NetSourceAmount, quote.FromCurrency},
			// 3-4: Target conversion leg (house_fx -> user in target currency)
			{houseTo.ID, walletdb.EntryDirectionDebit, calc.TargetAmount, quote.ToCurrency},
			{toWalletID, walletdb.EntryDirectionCredit, calc.TargetAmount, quote.ToCurrency},
		}
		if calc.FeeAmount > 0 {
			// 5-6: Fee leg (user -> fees in source currency)
			legs = append(legs,
				leg{fromWalletID, walletdb.EntryDirectionDebit, calc.FeeAmount, quote.FromCurrency},
				leg{feesFrom.ID, walletdb.EntryDirectionCredit, calc.FeeAmount, quote.FromCurrency},
			)
		}
		for _, l := range legs {
			if _, err := q.InsertEntry(ctx, walletdb.InsertEntryParams{
				TransactionID: txRow.ID,
				AccountID:     l.accID,
				Direction:     l.dir,
				Amount:        l.amt,
				Currency:      l.cur,
			}); err != nil {
				return err
			}
		}

		if err := q.InsertAuditLog(ctx, walletdb.InsertAuditLogParams{
			ActorID:  callerID,
			Action:   "fx.convert",
			TargetID: toWalletID,
			Metadata: mustJSON(map[string]any{"quote_id": quoteID, "source_amount": calc.SourceAmount, "target_amount": calc.TargetAmount}),
		}); err != nil {
			return err
		}

		out = FXConvertResult{
			TransactionID: txRow.ID,
			QuoteID:       quoteID,
			FromWalletID:  fromWalletID,
			ToWalletID:    toWalletID,
			SourceAmount:  calc.SourceAmount,
			FeeAmount:     calc.FeeAmount,
			TargetAmount:  calc.TargetAmount,
			FromCurrency:  quote.FromCurrency,
			ToCurrency:    quote.ToCurrency,
		}
		return nil
	}

	err := postgres.RetryTx(ctx, 3, func() error {
		return postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, runAttempt)
	})
	if err != nil {
		return FXConvertResult{}, err
	}
	return out, nil
}

func mustJSON(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}
