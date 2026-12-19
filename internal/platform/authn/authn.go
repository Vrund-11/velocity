package authn

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/argon2"

	"github.com/vrundupadhyay/payments/internal/platform/apperr"
	"github.com/vrundupadhyay/payments/internal/platform/httpx"
)

type ctxKey string

const (
	callerCtxKey   ctxKey = "authn_caller"
	rawTokenCtxKey ctxKey = "authn_raw_token"
)

type Caller struct {
	UserID uuid.UUID
	Email  string
	Roles  []string
}

func WithCaller(ctx context.Context, c Caller) context.Context {
	return context.WithValue(ctx, callerCtxKey, c)
}

func CallerFromContext(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerCtxKey).(Caller)
	return c, ok && c.UserID != uuid.Nil
}

func WithRawToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, rawTokenCtxKey, token)
}

func RawTokenFromContext(ctx context.Context) string {
	s, _ := ctx.Value(rawTokenCtxKey).(string)
	return s
}

type Claims struct {
	Email string   `json:"email,omitempty"`
	Roles []string `json:"roles,omitempty"`
	jwt.RegisteredClaims
}

type Signer struct {
	priv ed25519.PrivateKey
	kid  string
	ttl  time.Duration
}

func NewSigner(priv ed25519.PrivateKey, kid string, ttl time.Duration) *Signer {
	if kid == "" {
		kid = "dev-1"
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	return &Signer{priv: priv, kid: kid, ttl: ttl}
}

func (s *Signer) SignAccessToken(userID uuid.UUID, email string, roles []string) (string, error) {
	now := time.Now().UTC()
	claims := Claims{
		Email: email,
		Roles: roles,
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   userID.String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.ttl)),
		},
	}
	tok := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	tok.Header["kid"] = s.kid
	return tok.SignedString(s.priv)
}

type Verifier struct {
	pub ed25519.PublicKey
}

func NewVerifier(pub ed25519.PublicKey) *Verifier {
	return &Verifier{pub: pub}
}

func (v *Verifier) Verify(tokenString string) (Caller, error) {
	var claims Claims
	tok, err := jwt.ParseWithClaims(tokenString, &claims, func(t *jwt.Token) (any, error) {
		if t.Method.Alg() != jwt.SigningMethodEdDSA.Alg() {
			return nil, fmt.Errorf("unexpected signing method %q", t.Method.Alg())
		}
		return v.pub, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodEdDSA.Alg()}))
	if err != nil || !tok.Valid {
		return Caller{}, apperr.Unauthenticated("invalid_token", "invalid or expired access token")
	}
	uid, err := uuid.Parse(claims.Subject)
	if err != nil || uid == uuid.Nil {
		return Caller{}, apperr.Unauthenticated("invalid_token", "invalid token subject")
	}
	return Caller{UserID: uid, Email: claims.Email, Roles: claims.Roles}, nil
}

// HTTPMiddleware validates Bearer EdDSA JWTs and populates Caller + RawToken on context.
func HTTPMiddleware(v *Verifier, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, ok := ExtractBearer(r.Header.Get("Authorization"))
			if !ok {
				httpx.Error(w, r, logger, apperr.Unauthenticated("missing_token", "authorization bearer token is required"))
				return
			}
			caller, err := v.Verify(raw)
			if err != nil {
				httpx.Error(w, r, logger, err)
				return
			}
			ctx := WithRawToken(WithCaller(r.Context(), caller), raw)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// HasRole returns true if caller possesses role.
func HasRole(caller Caller, role string) bool {
	return slices.Contains(caller.Roles, role)
}

// RequireRole rejects callers lacking required role with 403 Forbidden.
func RequireRole(role string, logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller, ok := CallerFromContext(r.Context())
			if !ok {
				httpx.Error(w, r, logger, apperr.Unauthenticated("unauthenticated", "authenticated user required"))
				return
			}
			if !HasRole(caller, role) {
				httpx.Error(w, r, logger, apperr.Forbidden("forbidden", "missing required role "+role))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func ExtractBearer(hdr string) (string, bool) {
	if hdr == "" {
		return "", false
	}
	parts := strings.SplitN(hdr, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

// LoadPrivateKey parses an Ed25519 PKCS#8 private key from raw PEM or a file path.
func LoadPrivateKey(valOrPath string) (ed25519.PrivateKey, error) {
	pemBytes, err := readPEMOrFile(valOrPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid private key PEM")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse pkcs8 private key: %w", err)
	}
	edKey, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("private key is not Ed25519")
	}
	return edKey, nil
}

// LoadPublicKey parses an Ed25519 SPKI public key from raw PEM or a file path.
func LoadPublicKey(valOrPath string) (ed25519.PublicKey, error) {
	pemBytes, err := readPEMOrFile(valOrPath)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("invalid public key PEM")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse pkix public key: %w", err)
	}
	edKey, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("public key is not Ed25519")
	}
	return edKey, nil
}

func readPEMOrFile(valOrPath string) ([]byte, error) {
	s := strings.TrimSpace(valOrPath)
	if strings.Contains(s, "-----BEGIN ") {
		return []byte(s), nil
	}
	return os.ReadFile(s)
}

// GenerateDevKeypair writes dev-private.pem and dev-public.pem using Ed25519.
func GenerateDevKeypair(dir string) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return err
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})

	if err := os.WriteFile(filepath.Join(dir, "dev-private.pem"), privPEM, 0o600); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "dev-public.pem"), pubPEM, 0o644)
}

// PasswordHasher performs Argon2id PHC hashing bounded by a concurrency semaphore.
type PasswordHasher struct {
	sem       chan struct{}
	timeCost  uint32
	memoryKB  uint32
	threads   uint8
	keyLen    uint32
	dummyHash string
}

func NewPasswordHasher(maxConcurrent int) *PasswordHasher {
	if maxConcurrent <= 0 {
		maxConcurrent = 6
	}
	h := &PasswordHasher{
		sem:      make(chan struct{}, maxConcurrent),
		timeCost: 3,
		memoryKB: 64 * 1024,
		threads:  2,
		keyLen:   32,
	}
	dummy, _ := h.Hash(context.Background(), "dummy-password-for-constant-timing")
	h.dummyHash = dummy
	return h
}

func (h *PasswordHasher) Hash(ctx context.Context, password string) (string, error) {
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	var salt [16]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return "", err
	}
	sum := argon2.IDKey([]byte(password), salt[:], h.timeCost, h.memoryKB, h.threads, h.keyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		h.memoryKB,
		h.timeCost,
		h.threads,
		base64.RawStdEncoding.EncodeToString(salt[:]),
		base64.RawStdEncoding.EncodeToString(sum),
	), nil
}

func (h *PasswordHasher) Verify(ctx context.Context, password, encoded string) (bool, error) {
	select {
	case h.sem <- struct{}{}:
		defer func() { <-h.sem }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false, errors.New("invalid argon2id PHC hash")
	}
	var mem, t uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &mem, &t, &p); err != nil {
		return false, err
	}
	if _, err := strconv.Atoi(strings.TrimPrefix(parts[2], "v=")); err != nil {
		return false, err
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, err
	}
	wantSum, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil {
		return false, err
	}
	gotSum := argon2.IDKey([]byte(password), salt, t, mem, p, uint32(len(wantSum)))
	return subtle.ConstantTimeCompare(gotSum, wantSum) == 1, nil
}

// DummyVerify runs an Argon2id verification on unknown emails to mask user-existence timing.
func (h *PasswordHasher) DummyVerify(ctx context.Context, password string) {
	_, _ = h.Verify(ctx, password, h.dummyHash)
}
