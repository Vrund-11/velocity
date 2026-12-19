package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/vrundupadhyay/payments/internal/auth/authdb"
	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
)

const refreshTTL = 7 * 24 * time.Hour

type User struct {
	ID        uuid.UUID `json:"id"`
	Email     string    `json:"email"`
	Roles     []string  `json:"roles"`
	CreatedAt time.Time `json:"created_at"`
}

type TokenPair struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int64  `json:"expires_in"`
	User         User   `json:"user"`
}

type Service struct {
	pool    *pgxpool.Pool
	queries *authdb.Queries
	hasher  *authn.PasswordHasher
	signer  *authn.Signer
}

func NewService(pool *pgxpool.Pool, hasher *authn.PasswordHasher, signer *authn.Signer) *Service {
	return &Service{
		pool:    pool,
		queries: authdb.New(pool),
		hasher:  hasher,
		signer:  signer,
	}
}

func (s *Service) Register(ctx context.Context, email, password string) (TokenPair, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	details := map[string]string{}
	if !strings.Contains(email, "@") || len(email) < 5 {
		details["email"] = "valid email is required"
	}
	if len(password) < 8 {
		details["password"] = "password must be at least 8 characters"
	}
	if len(details) > 0 {
		return TokenPair{}, apperr.Validation("invalid registration request", details)
	}

	pwHash, err := s.hasher.Hash(ctx, password)
	if err != nil {
		return TokenPair{}, apperr.Internal(err)
	}

	var out TokenPair
	err = postgres.InTx(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		u, err := q.CreateUser(ctx, authdb.CreateUserParams{
			Email:        email,
			PasswordHash: pwHash,
		})
		if err != nil {
			if postgres.IsSQLState(err, "23505") {
				return apperr.Conflict("email_exists", "email already registered")
			}
			return apperr.Internal(err)
		}
		out, err = s.issueSessionTx(ctx, q, User{ID: u.ID, Email: u.Email, Roles: u.Roles, CreatedAt: u.CreatedAt}, uuid.New(), pgtype.UUID{})
		return err
	})
	return out, err
}

func (s *Service) Login(ctx context.Context, email, password string) (TokenPair, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || password == "" {
		return TokenPair{}, apperr.Validation("invalid login request", map[string]string{"credentials": "email and password are required"})
	}

	u, err := s.queries.GetUserByEmail(ctx, email)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			s.hasher.DummyVerify(ctx, password)
			return TokenPair{}, apperr.Unauthenticated("invalid_credentials", "invalid email or password")
		}
		return TokenPair{}, apperr.Internal(err)
	}
	ok, err := s.hasher.Verify(ctx, password, u.PasswordHash)
	if err != nil {
		return TokenPair{}, apperr.Internal(err)
	}
	if !ok {
		return TokenPair{}, apperr.Unauthenticated("invalid_credentials", "invalid email or password")
	}

	var out TokenPair
	err = postgres.InTx(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		out, err = s.issueSessionTx(ctx, s.queries.WithTx(tx), User{ID: u.ID, Email: u.Email, Roles: u.Roles, CreatedAt: u.CreatedAt}, uuid.New(), pgtype.UUID{})
		return err
	})
	return out, err
}

func (s *Service) Refresh(ctx context.Context, rawRefresh string) (TokenPair, error) {
	hash, err := hashRefreshToken(rawRefresh)
	if err != nil {
		return TokenPair{}, apperr.Unauthenticated("invalid_refresh_token", "invalid refresh token")
	}

	var reuseDetected bool
	var out TokenPair
	err = postgres.InTx(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		rt, err := q.GetRefreshTokenByHashForUpdate(ctx, hash)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.Unauthenticated("invalid_refresh_token", "invalid refresh token")
			}
			return apperr.Internal(err)
		}

		// Replay of an already-rotated OR revoked token signals theft -> revoke whole family and COMMIT revocation!
		if rt.RotatedAt.Valid || rt.RevokedAt.Valid {
			if err := q.RevokeRefreshFamily(ctx, rt.FamilyID); err != nil {
				return apperr.Internal(err)
			}
			reuseDetected = true
			return nil
		}
		if rt.ExpiresAt.Before(time.Now()) {
			return apperr.Unauthenticated("refresh_token_expired", "refresh token expired")
		}

		if err := q.MarkRefreshTokenRotated(ctx, rt.ID); err != nil {
			return apperr.Internal(err)
		}
		u, err := q.GetUserByID(ctx, rt.UserID)
		if err != nil {
			return apperr.Internal(err)
		}
		parent := pgtype.UUID{Bytes: rt.ID, Valid: true}
		out, err = s.issueSessionTx(ctx, q, User{ID: u.ID, Email: u.Email, Roles: u.Roles, CreatedAt: u.CreatedAt}, rt.FamilyID, parent)
		return err
	})
	if err != nil {
		return TokenPair{}, err
	}
	if reuseDetected {
		return TokenPair{}, apperr.Unauthenticated("refresh_token_reused", "refresh token reuse detected; session family revoked")
	}
	return out, nil
}

func (s *Service) Logout(ctx context.Context, rawRefresh string) error {
	hash, err := hashRefreshToken(rawRefresh)
	if err != nil {
		return apperr.Unauthenticated("invalid_refresh_token", "invalid refresh token")
	}
	return postgres.InTx(ctx, s.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
		q := s.queries.WithTx(tx)
		rt, err := q.GetRefreshTokenByHashForUpdate(ctx, hash)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return apperr.Internal(err)
		}
		return q.RevokeRefreshFamily(ctx, rt.FamilyID)
	})
}

func (s *Service) Me(ctx context.Context, userID uuid.UUID) (User, error) {
	u, err := s.queries.GetUserByID(ctx, userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return User{}, apperr.NotFound("user_not_found", "user not found")
		}
		return User{}, apperr.Internal(err)
	}
	return User{ID: u.ID, Email: u.Email, Roles: u.Roles, CreatedAt: u.CreatedAt}, nil
}

func (s *Service) issueSessionTx(ctx context.Context, q *authdb.Queries, user User, familyID uuid.UUID, parentID pgtype.UUID) (TokenPair, error) {
	var rawBytes [32]byte
	if _, err := rand.Read(rawBytes[:]); err != nil {
		return TokenPair{}, apperr.Internal(err)
	}
	rawRefresh := base64.RawURLEncoding.EncodeToString(rawBytes[:])
	sum := sha256.Sum256(rawBytes[:])

	if _, err := q.InsertRefreshToken(ctx, authdb.InsertRefreshTokenParams{
		UserID:    user.ID,
		TokenHash: sum[:],
		FamilyID:  familyID,
		ParentID:  parentID,
		ExpiresAt: time.Now().UTC().Add(refreshTTL),
	}); err != nil {
		return TokenPair{}, apperr.Internal(err)
	}

	access, err := s.signer.SignAccessToken(user.ID, user.Email, user.Roles)
	if err != nil {
		return TokenPair{}, apperr.Internal(err)
	}
	return TokenPair{
		AccessToken:  access,
		RefreshToken: rawRefresh,
		TokenType:    "Bearer",
		ExpiresIn:    900,
		User:         user,
	}, nil
}

func hashRefreshToken(raw string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(b) != 32 {
		return nil, errors.New("bad refresh token format")
	}
	sum := sha256.Sum256(b)
	return sum[:], nil
}
