package transfer

import (
	"log/slog"
	"net/http"

	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

type Handler struct {
	svc      *Service
	verifier *authn.Verifier
	logger   *slog.Logger
}

func NewHandler(svc *Service, verifier *authn.Verifier, logger *slog.Logger) *Handler {
	return &Handler{svc: svc, verifier: verifier, logger: logger}
}

func (h *Handler) Register(mux *http.ServeMux) {
	authMW := authn.HTTPMiddleware(h.verifier, h.logger)
	reviewMW := authn.RequireRole("reviewer", h.logger)
	mux.Handle("POST /v1/transfers", authMW(http.HandlerFunc(h.initiate)))
	mux.Handle("GET /v1/transfers/{id}", authMW(http.HandlerFunc(h.getTransfer)))
	mux.Handle("POST /v1/transfers/{id}/approve", authMW(reviewMW(http.HandlerFunc(h.approveTransfer))))
	mux.Handle("POST /v1/transfers/{id}/reject", authMW(reviewMW(http.HandlerFunc(h.rejectTransfer))))
}

type initiateReq struct {
	FromWalletID string `json:"from_wallet_id"`
	ToWalletID   string `json:"to_wallet_id"`
	Amount       int64  `json:"amount"`
	Description  string `json:"description"`
}

func (h *Handler) initiate(w http.ResponseWriter, r *http.Request) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, h.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	var req initiateReq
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

	view, replayed, err := h.svc.InitiateTransfer(r.Context(), CreateTransferInput{
		UserID:         caller.UserID,
		FromWalletID:   fromID,
		ToWalletID:     toID,
		Amount:         req.Amount,
		Description:    req.Description,
		IdempotencyKey: r.Header.Get("Idempotency-Key"),
	})
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	if replayed {
		w.Header().Set("Idempotency-Replayed", "true")
	}
	w.Header().Set("Location", "/v1/transfers/"+view.ID.String())
	httpx.WriteJSON(w, http.StatusAccepted, view)
}

func (h *Handler) getTransfer(w http.ResponseWriter, r *http.Request) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, h.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(w, r, h.logger, apperr.Validation("invalid id", map[string]string{"id": "must be a valid UUID"}))
		return
	}
	view, err := h.svc.GetTransfer(r.Context(), caller.UserID, id)
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}

func (h *Handler) approveTransfer(w http.ResponseWriter, r *http.Request) {
	h.reviewTransfer(w, r, true)
}

func (h *Handler) rejectTransfer(w http.ResponseWriter, r *http.Request) {
	h.reviewTransfer(w, r, false)
}

func (h *Handler) reviewTransfer(w http.ResponseWriter, r *http.Request, approve bool) {
	caller, ok := authn.CallerFromContext(r.Context())
	if !ok {
		httpx.Error(w, r, h.logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		httpx.Error(w, r, h.logger, apperr.Validation("invalid id", map[string]string{"id": "must be a valid UUID"}))
		return
	}
	view, err := h.svc.ReviewTransfer(r.Context(), caller.UserID, id, approve, "")
	if err != nil {
		httpx.Error(w, r, h.logger, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}
