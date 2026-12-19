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
}

func NewHandler(svc *Service, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, logger: logger}
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /v1/wallets", h.createWallet)
	mux.HandleFunc("GET /v1/wallets/{id}", h.getWallet)
	mux.HandleFunc("GET /v1/wallets/{id}/balance", h.getBalance)
	mux.HandleFunc("POST /v1/wallets/{id}/deposits", h.deposit)
	mux.HandleFunc("GET /v1/wallets/{id}/entries", h.listEntries)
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
