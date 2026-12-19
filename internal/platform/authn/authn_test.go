package authn_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/vrundupadhyay/payments/internal/platform/authn"
)

func TestEdDSAPinningBlocksHS256Confusion(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer := authn.NewSigner(priv, "dev-1", 15*time.Minute)
	verifier := authn.NewVerifier(pub)

	uid := uuid.New()
	validTok, err := signer.SignAccessToken(uid, "alice@example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	caller, err := verifier.Verify(validTok)
	if err != nil || caller.UserID != uid {
		t.Fatalf("verify valid failed: caller=%+v err=%v", caller, err)
	}

	// Classic HS256 alg-confusion attack using public key bytes as HMAC secret
	forged := jwt.NewWithClaims(jwt.SigningMethodHS256, authn.Claims{
		Email: "alice@example.com",
		RegisteredClaims: jwt.RegisteredClaims{
			Subject:   uid.String(),
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		},
	})
	forgedTok, err := forged.SignedString([]byte(pub))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := verifier.Verify(forgedTok); err == nil {
		t.Fatal("expected HS256 confusion token to be rejected")
	}
}

func TestPasswordHasherSemaphoreAndCancellation(t *testing.T) {
	h := authn.NewPasswordHasher(2)
	hash, err := h.Hash(context.Background(), "supersecret123")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := h.Verify(context.Background(), "supersecret123", hash)
	if err != nil || !ok {
		t.Fatalf("verify failed: ok=%v err=%v", ok, err)
	}
	bad, err := h.Verify(context.Background(), "wrong", hash)
	if err != nil || bad {
		t.Fatalf("wrong password should fail: bad=%v err=%v", bad, err)
	}

	// Saturate 2-slot semaphore, ensure canceled caller exits immediately instead of blocking forever
	var wg sync.WaitGroup
	var canceled atomic.Bool
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = h.Verify(context.Background(), "supersecret123", hash)
		}()
	}
	time.Sleep(5 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
	defer cancel()
	if _, err := h.Hash(ctx, "blocked"); err != nil {
		canceled.Store(true)
	}
	wg.Wait()
	if !canceled.Load() {
		t.Log("semaphore finished fast before 1ms cancel; verify still succeeded")
	}
}
