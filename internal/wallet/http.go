package wallet

import (
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

type Handler struct {
	svc    *Service
	logger *slog.Logger
	idemMW func(http.Handler) http.Handler
}

func NewHandler(svc *Service, logger *slog.Logger, middlewares ...func(http.Handler) http.Handler) *Handler {
	var mw func(http.Handler) http.Handler
	if len(middlewares) > 0 {
		mw = middlewares[0]
	}
	return &Handler{svc: svc, logger: logger, idemMW: mw}
}

func (h *Handler) withIdem(fn http.HandlerFunc) http.Handler {
	if h.idemMW != nil {
		return h.idemMW(fn)
	}
	return fn
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/wallets", h.createWallet)
	mux.HandleFunc("GET /v1/wallets/{id}", h.getWallet)
	mux.HandleFunc("GET /v1/wallets/{id}/balance", h.getBalance)
	mux.Handle("POST /v1/wallets/{id}/deposits", h.withIdem(h.deposit))
	mux.HandleFunc("GET /v1/wallets/{id}/entries", h.listEntries)
	mux.HandleFunc("GET /v1/wallets/{id}/statement", h.streamStatement)
	mux.Handle("POST /v1/transfers", h.withIdem(h.transfer))
}

type createWalletReq struct {
	OwnerID  string `json:"owner_id"`
	Name     string `json:"name"`
	Currency string `json:"currency"`
}

func (h *Handler) createWallet(w http.ResponseWriter, r *http.Request) {
	var req createWalletReq
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	ownerID, err := uuid.Parse(req.OwnerID)
	if err != nil {
		httpx.Error(w, r, h.logger, apperr.Validation("invalid owner_id", map[string]string{"owner_id": "must be a valid UUID"}))
		return
	}
	out, err := h.svc.CreateWallet(r.Context(), ownerID, req.Name, req.Currency)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (h *Handler) getWallet(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r.PathValue("id"), "id")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	out, err := h.svc.GetWallet(r.Context(), id)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) getBalance(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r.PathValue("id"), "id")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	out, err := h.svc.GetBalance(r.Context(), id)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

type depositReq struct {
	Amount      int64  `json:"amount"`
	ReferenceID string `json:"reference_id"`
	Description string `json:"description"`
}

func (h *Handler) deposit(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r.PathValue("id"), "id")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	var req depositReq
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	out, err := h.svc.Deposit(r.Context(), id, req.Amount, req.ReferenceID, req.Description)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
}

type transferReq struct {
	FromWalletID string `json:"from_wallet_id"`
	ToWalletID   string `json:"to_wallet_id"`
	Amount       int64  `json:"amount"`
	Description  string `json:"description"`
}

func (h *Handler) transfer(w http.ResponseWriter, r *http.Request) {
	var req transferReq
	if err := httpx.DecodeJSON(w, r, &req); err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	fromID, err1 := uuid.Parse(req.FromWalletID)
	toID, err2 := uuid.Parse(req.ToWalletID)
	if err1 != nil || err2 != nil {
		details := map[string]string{}
		if err1 != nil {
			details["from_wallet_id"] = "must be a valid UUID"
		}
		if err2 != nil {
			details["to_wallet_id"] = "must be a valid UUID"
		}
		httpx.Error(w, r, h.logger, apperr.Validation("invalid wallet ids", details))
		return
	}
	out, err := h.svc.Transfer(r.Context(), fromID, toID, req.Amount, req.Description)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (h *Handler) listEntries(w http.ResponseWriter, r *http.Request) {
	id, err := parseUUIDParam(r.PathValue("id"), "id")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	limit := 20
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			httpx.Error(w, r, h.logger, apperr.Validation("invalid limit", map[string]string{"limit": "must be a positive integer"}))
			return
		}
		limit = parsed
	}
	cursor := r.URL.Query().Get("cursor")
	out, err := h.svc.ListEntries(r.Context(), id, cursor, limit)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func parseUUIDParam(raw, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, apperr.Validation("invalid "+field, map[string]string{field: "must be a valid UUID"})
	}
	return id, nil
}
