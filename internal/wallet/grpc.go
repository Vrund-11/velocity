package wallet

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/google/uuid"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"

	walletv1 "github.com/vrundupadhyay/payments/gen/wallet/v1"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/grpcx"
	"github.com/vrundupadhyay/payments/internal/platform/idempotency"
)

type GRPCServer struct {
	walletv1.UnimplementedWalletServiceServer
	svc    *Service
	idem   *idempotency.Store
	logger *slog.Logger
}

func NewGRPCServer(svc *Service, idem *idempotency.Store, logger *slog.Logger) *GRPCServer {
	return &GRPCServer{svc: svc, idem: idem, logger: logger}
}

func callerIDFromCtx(ctx context.Context) (uuid.UUID, error) {
	c, ok := authn.CallerFromContext(ctx)
	if !ok {
		return uuid.Nil, apperr.Unauthenticated("unauthenticated", "authenticated caller required")
	}
	return c.UserID, nil
}

func idemKeyFromMetadata(ctx context.Context) string {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		if vals := md.Get(grpcx.IdempotencyMeta); len(vals) > 0 {
			return vals[0]
		}
	}
	return ""
}

func toProtoWallet(w Wallet) *walletv1.Wallet {
	return &walletv1.Wallet{
		Id:        w.ID.String(),
		OwnerId:   w.OwnerID.String(),
		Name:      w.Name,
		Currency:  w.Currency,
		CreatedAt: timestamppb.New(w.CreatedAt),
	}
}

func (g *GRPCServer) CreateWallet(ctx context.Context, req *walletv1.CreateWalletRequest) (*walletv1.CreateWalletResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	w, err := g.svc.CreateWallet(ctx, callerID, req.GetName(), req.GetCurrency())
	if err != nil {
		return nil, err
	}
	return &walletv1.CreateWalletResponse{Wallet: toProtoWallet(w)}, nil
}

func (g *GRPCServer) GetWallet(ctx context.Context, req *walletv1.GetWalletRequest) (*walletv1.GetWalletResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetId())
	if err != nil {
		return nil, apperr.Validation("invalid id", map[string]string{"id": "must be a valid UUID"})
	}
	w, err := g.svc.GetWallet(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.OwnerID != callerID {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	return &walletv1.GetWalletResponse{Wallet: toProtoWallet(w)}, nil
}

func (g *GRPCServer) GetBalance(ctx context.Context, req *walletv1.GetBalanceRequest) (*walletv1.GetBalanceResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetWalletId())
	if err != nil {
		return nil, apperr.Validation("invalid wallet_id", map[string]string{"wallet_id": "must be a valid UUID"})
	}
	w, err := g.svc.GetWallet(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.OwnerID != callerID {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}
	bal, err := g.svc.GetBalance(ctx, id)
	if err != nil {
		return nil, err
	}
	return &walletv1.GetBalanceResponse{
		WalletId: bal.WalletID.String(),
		Currency: bal.Currency,
		Balance:  bal.Balance,
	}, nil
}

func (g *GRPCServer) Deposit(ctx context.Context, req *walletv1.DepositRequest) (*walletv1.DepositResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetWalletId())
	if err != nil {
		return nil, apperr.Validation("invalid wallet_id", map[string]string{"wallet_id": "must be a valid UUID"})
	}
	w, err := g.svc.GetWallet(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.OwnerID != callerID {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}

	idemKey := idemKeyFromMetadata(ctx)
	if g.idem != nil && idemKey != "" {
		rawReq, _ := json.Marshal(req)
		scope := fmt.Sprintf("grpc:Deposit:%s:%s", callerID.String(), id.String())
		fp := idempotency.Fingerprint("GRPC", scope, rawReq)
		rawResp, _, err := g.idem.ExecuteJSON(ctx, scope, idemKey, fp, func(txCtx context.Context) ([]byte, error) {
			res, err := g.svc.Deposit(txCtx, id, req.GetAmount(), req.GetReferenceId(), req.GetDescription())
			if err != nil {
				return nil, err
			}
			return json.Marshal(res)
		})
		if err != nil {
			return nil, err
		}
		var res DepositResult
		if err := json.Unmarshal(rawResp, &res); err != nil {
			return nil, apperr.Internal(err)
		}
		return &walletv1.DepositResponse{
			TransactionId: res.TransactionID.String(),
			WalletId:      res.WalletID.String(),
			Amount:        res.Amount,
			Currency:      res.Currency,
			ReferenceId:   res.ReferenceID,
			Balance:       res.Balance,
		}, nil
	}

	res, err := g.svc.Deposit(ctx, id, req.GetAmount(), req.GetReferenceId(), req.GetDescription())
	if err != nil {
		return nil, err
	}
	return &walletv1.DepositResponse{
		TransactionId: res.TransactionID.String(),
		WalletId:      res.WalletID.String(),
		Amount:        res.Amount,
		Currency:      res.Currency,
		ReferenceId:   res.ReferenceID,
		Balance:       res.Balance,
	}, nil
}

func (g *GRPCServer) GetEntries(ctx context.Context, req *walletv1.GetEntriesRequest) (*walletv1.GetEntriesResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(req.GetWalletId())
	if err != nil {
		return nil, apperr.Validation("invalid wallet_id", map[string]string{"wallet_id": "must be a valid UUID"})
	}
	w, err := g.svc.GetWallet(ctx, id)
	if err != nil {
		return nil, err
	}
	if w.OwnerID != callerID {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}

	page, err := g.svc.ListEntries(ctx, id, req.GetCursor(), int(req.GetLimit()))
	if err != nil {
		return nil, err
	}
	entries := make([]*walletv1.Entry, 0, len(page.Entries))
	for _, e := range page.Entries {
		entries = append(entries, &walletv1.Entry{
			Id:            e.ID,
			TransactionId: e.TransactionID.String(),
			Direction:     e.Direction,
			Amount:        e.Amount,
			Currency:      e.Currency,
			CreatedAt:     timestamppb.New(e.CreatedAt),
		})
	}
	return &walletv1.GetEntriesResponse{
		Entries:    entries,
		NextCursor: page.NextCursor,
	}, nil
}

func (g *GRPCServer) Transfer(ctx context.Context, req *walletv1.TransferRequest) (*walletv1.TransferResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	fromID, err1 := uuid.Parse(req.GetFromWalletId())
	toID, err2 := uuid.Parse(req.GetToWalletId())
	if err1 != nil || err2 != nil {
		details := map[string]string{}
		if err1 != nil {
			details["from_wallet_id"] = "must be a valid UUID"
		}
		if err2 != nil {
			details["to_wallet_id"] = "must be a valid UUID"
		}
		return nil, apperr.Validation("invalid wallet ids", details)
	}

	fromW, err := g.svc.GetWallet(ctx, fromID)
	if err != nil {
		return nil, err
	}
	if fromW.OwnerID != callerID {
		return nil, apperr.NotFound("wallet_not_found", "wallet not found")
	}

	idemKey := idemKeyFromMetadata(ctx)
	if g.idem != nil && idemKey != "" {
		rawReq, _ := json.Marshal(req)
		scope := fmt.Sprintf("grpc:Transfer:%s", callerID.String())
		fp := idempotency.Fingerprint("GRPC", scope, rawReq)
		rawResp, _, err := g.idem.ExecuteJSON(ctx, scope, idemKey, fp, func(txCtx context.Context) ([]byte, error) {
			res, err := g.svc.Transfer(txCtx, fromID, toID, req.GetAmount(), req.GetDescription())
			if err != nil {
				return nil, err
			}
			return json.Marshal(res)
		})
		if err != nil {
			return nil, err
		}
		var res TransferResult
		if err := json.Unmarshal(rawResp, &res); err != nil {
			return nil, apperr.Internal(err)
		}
		return &walletv1.TransferResponse{
			TransactionId: res.TransactionID.String(),
			FromWalletId:  res.FromWalletID.String(),
			ToWalletId:    res.ToWalletID.String(),
			Amount:        res.Amount,
			Currency:      res.Currency,
			Description:   res.Description,
			CreatedAt:     timestamppb.New(res.CreatedAt),
		}, nil
	}

	res, err := g.svc.Transfer(ctx, fromID, toID, req.GetAmount(), req.GetDescription())
	if err != nil {
		return nil, err
	}
	return &walletv1.TransferResponse{
		TransactionId: res.TransactionID.String(),
		FromWalletId:  res.FromWalletID.String(),
		ToWalletId:    res.ToWalletID.String(),
		Amount:        res.Amount,
		Currency:      res.Currency,
		Description:   res.Description,
		CreatedAt:     timestamppb.New(res.CreatedAt),
	}, nil
}

func (g *GRPCServer) QuoteFX(ctx context.Context, req *walletv1.QuoteFXRequest) (*walletv1.QuoteFXResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	pgStore, ok := g.svc.store.(*PGStore)
	if !ok {
		return nil, apperr.Internal(fmt.Errorf("fx requires pg store"))
	}
	q, err := pgStore.CreateFXQuote(ctx, callerID, req.GetFromCurrency(), req.GetToCurrency(), req.GetAmount())
	if err != nil {
		return nil, err
	}
	return &walletv1.QuoteFXResponse{
		QuoteId:         q.QuoteID.String(),
		FromCurrency:    q.FromCurrency,
		ToCurrency:      q.ToCurrency,
		SourceAmount:    q.SourceAmount,
		FeeAmount:       q.FeeAmount,
		NetSourceAmount: q.NetSourceAmount,
		TargetAmount:    q.TargetAmount,
		RateScaled:      q.RateScaled,
		FeeBps:          q.FeeBps,
		ExpiresAt:       timestamppb.New(q.ExpiresAt),
	}, nil
}

func (g *GRPCServer) ConvertFX(ctx context.Context, req *walletv1.ConvertFXRequest) (*walletv1.ConvertFXResponse, error) {
	callerID, err := callerIDFromCtx(ctx)
	if err != nil {
		return nil, err
	}
	pgStore, ok := g.svc.store.(*PGStore)
	if !ok {
		return nil, apperr.Internal(fmt.Errorf("fx requires pg store"))
	}
	qID, err1 := uuid.Parse(req.GetQuoteId())
	fromID, err2 := uuid.Parse(req.GetFromWalletId())
	toID, err3 := uuid.Parse(req.GetToWalletId())
	if err1 != nil || err2 != nil || err3 != nil {
		return nil, apperr.Validation("invalid UUID parameter", map[string]string{"ids": "quote_id, from_wallet_id, and to_wallet_id must be valid UUIDs"})
	}

	execConvert := func(txCtx context.Context) (FXConvertResult, error) {
		return pgStore.ConvertFX(txCtx, callerID, qID, fromID, toID, req.GetAmount())
	}

	var res FXConvertResult
	idemKey := idemKeyFromMetadata(ctx)
	if g.idem != nil && idemKey != "" {
		rawReq, _ := json.Marshal(req)
		scope := fmt.Sprintf("grpc:ConvertFX:%s", callerID.String())
		fp := idempotency.Fingerprint("GRPC", scope, rawReq)
		rawResp, _, err := g.idem.ExecuteJSON(ctx, scope, idemKey, fp, func(txCtx context.Context) ([]byte, error) {
			r, err := execConvert(txCtx)
			if err != nil {
				return nil, err
			}
			return json.Marshal(r)
		})
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(rawResp, &res); err != nil {
			return nil, apperr.Internal(err)
		}
	} else {
		res, err = execConvert(ctx)
		if err != nil {
			return nil, err
		}
	}

	return &walletv1.ConvertFXResponse{
		TransactionId: res.TransactionID.String(),
		QuoteId:       res.QuoteID.String(),
		FromWalletId:  res.FromWalletID.String(),
		ToWalletId:    res.ToWalletID.String(),
		SourceAmount:  res.SourceAmount,
		FeeAmount:     res.FeeAmount,
		TargetAmount:  res.TargetAmount,
		FromCurrency:  res.FromCurrency,
		ToCurrency:    res.ToCurrency,
	}, nil
}
