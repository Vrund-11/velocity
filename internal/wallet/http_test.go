package wallet_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
	"github.com/vrundupadhyay/payments/internal/wallet"
)

type fakeStore struct {
	wallets map[uuid.UUID]wallet.Wallet
	systems map[uuid.UUID]bool
	bal     map[uuid.UUID]int64
	entries map[uuid.UUID][]wallet.EntryItem
	nextID  int64
}

func newFakeStore(sysID uuid.UUID) *fakeStore {
	return &fakeStore{
		wallets: map[uuid.UUID]wallet.Wallet{},
		systems: map[uuid.UUID]bool{sysID: true},
		bal:     map[uuid.UUID]int64{},
		entries: map[uuid.UUID][]wallet.EntryItem{},
		nextID:  1,
	}
}

func (f *fakeStore) CreateWallet(_ context.Context, ownerID uuid.UUID, name, currency string) (wallet.Wallet, error) {
	for _, w := range f.wallets {
		if w.OwnerID == ownerID && w.Currency == currency {
			return wallet.Wallet{}, apperr.Conflict("wallet_exists", "duplicate wallet")
		}
	}
	w := wallet.Wallet{ID: uuid.New(), OwnerID: ownerID, Name: name, Currency: currency, CreatedAt: time.Now().UTC()}
	f.wallets[w.ID] = w
	return w, nil
}

func (f *fakeStore) GetWallet(_ context.Context, id uuid.UUID) (wallet.Wallet, error) {
	w, ok := f.wallets[id]
	if !ok || f.systems[id] {
		return wallet.Wallet{}, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	return w, nil
}

func (f *fakeStore) GetBalance(_ context.Context, id uuid.UUID) (wallet.Balance, error) {
	w, ok := f.wallets[id]
	if !ok || f.systems[id] {
		return wallet.Balance{}, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	return wallet.Balance{WalletID: id, Currency: w.Currency, Balance: f.bal[id]}, nil
}

func (f *fakeStore) Deposit(_ context.Context, id uuid.UUID, amount int64, ref, _ string) (wallet.DepositResult, error) {
	w, ok := f.wallets[id]
	if !ok || f.systems[id] {
		return wallet.DepositResult{}, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	f.bal[id] += amount
	txID := uuid.New()
	item := wallet.EntryItem{ID: f.nextID, TransactionID: txID, Direction: "credit", Amount: amount, Currency: w.Currency, CreatedAt: time.Now().UTC()}
	f.nextID++
	f.entries[id] = append([]wallet.EntryItem{item}, f.entries[id]...)
	return wallet.DepositResult{TransactionID: txID, WalletID: id, Amount: amount, Currency: w.Currency, ReferenceID: ref, Balance: f.bal[id]}, nil
}

func (f *fakeStore) ListEntries(_ context.Context, id uuid.UUID, cursorID int64, limit int32) ([]wallet.EntryItem, error) {
	if _, ok := f.wallets[id]; !ok || f.systems[id] {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	var out []wallet.EntryItem
	for _, e := range f.entries[id] {
		if cursorID == 0 || e.ID < cursorID {
			out = append(out, e)
			if len(out) == int(limit) {
				break
			}
		}
	}
	return out, nil
}

func (f *fakeStore) Transfer(_ context.Context, fromID, toID uuid.UUID, amount int64, desc string) (wallet.TransferResult, error) {
	from, ok1 := f.wallets[fromID]
	to, ok2 := f.wallets[toID]
	if !ok1 || !ok2 || f.systems[fromID] || f.systems[toID] {
		return wallet.TransferResult{}, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	if from.Currency != to.Currency {
		return wallet.TransferResult{}, apperr.Rule("currency_mismatch", "currency mismatch")
	}
	if f.bal[fromID] < amount {
		return wallet.TransferResult{}, wallet.ErrInsufficientFunds
	}
	f.bal[fromID] -= amount
	f.bal[toID] += amount
	return wallet.TransferResult{
		TransactionID: uuid.New(),
		FromWalletID:  fromID,
		ToWalletID:    toID,
		Amount:        amount,
		Currency:      from.Currency,
		Description:   desc,
		CreatedAt:     time.Now().UTC(),
	}, nil
}

func TestWalletHTTPRoutesAndKeyset(t *testing.T) {
	sysID := uuid.MustParse("99999999-9999-9999-9999-999999999999")
	store := newFakeStore(sysID)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	mux := http.NewServeMux()
	wallet.NewHandler(wallet.NewService(store), logger).Register(mux)
	srv := httpx.Chain(mux, logger)

	owner := uuid.New()

	// 1. Create wallet
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/wallets", bytes.NewBufferString(`{"owner_id":"`+owner.String()+`","name":"Primary USD","currency":"USD"}`))
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d body=%s", rec.Code, rec.Body.String())
	}
	var created wallet.Wallet
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}

	// 2. Deposit twice (2500 + 1050)
	for _, body := range []string{
		`{"amount":2500,"reference_id":"ach-1","description":"Initial"}`,
		`{"amount":1050,"reference_id":"ach-2","description":"Topup"}`,
	} {
		rec = httptest.NewRecorder()
		srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/wallets/"+created.ID.String()+"/deposits", strings.NewReader(body)))
		if rec.Code != http.StatusCreated {
			t.Fatalf("deposit status = %d body=%s", rec.Code, rec.Body.String())
		}
	}

	// 3. Balance == 3550
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets/"+created.ID.String()+"/balance", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"balance":3550`) {
		t.Fatalf("balance got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 4. Keyset paging stability even after concurrent new deposit
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets/"+created.ID.String()+"/entries?limit=1", nil))
	var p1 wallet.EntriesPage
	_ = json.Unmarshal(rec.Body.Bytes(), &p1)
	if len(p1.Entries) != 1 || p1.Entries[0].Amount != 1050 || p1.NextCursor == "" {
		t.Fatalf("unexpected page1: %+v", p1)
	}
	// Insert newer entry #3 before fetching page 2
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/wallets/"+created.ID.String()+"/deposits", strings.NewReader(`{"amount":500,"reference_id":"ach-3"}`)))

	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets/"+created.ID.String()+"/entries?limit=1&cursor="+p1.NextCursor, nil))
	var p2 wallet.EntriesPage
	_ = json.Unmarshal(rec.Body.Bytes(), &p2)
	if len(p2.Entries) != 1 || p2.Entries[0].Amount != 2500 {
		t.Fatalf("page2 drifted! got %+v, want amount=2500", p2)
	}

	// 5. System account hidden -> 404
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets/"+sysID.String(), nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("system account status = %d, want 404", rec.Code)
	}

	// 6. Invalid cursor -> 422
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/wallets/"+created.ID.String()+"/entries?cursor=not-valid!!", nil))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid cursor status = %d, want 422", rec.Code)
	}

	// 7. Unknown field -> 400
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/wallets", strings.NewReader(`{"owner_id":"`+owner.String()+`","name":"x","currency":"USD","extra":true}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", rec.Code)
	}
}
