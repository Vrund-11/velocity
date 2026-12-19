package auth_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/vrundupadhyay/payments/internal/auth"
	"github.com/vrundupadhyay/payments/internal/platform/authn"
	"github.com/vrundupadhyay/payments/internal/platform/postgres"
)

func testAuthDSN() string {
	if v := os.Getenv("TEST_AUTH_DB_DSN"); v != "" {
		return v
	}
	return "postgres://payments:payments@localhost:5433/auth?sslmode=disable"
}

func TestRegisterLoginAndRefreshFamilyRevocation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, testAuthDSN(), 10)
	if err != nil {
		t.Skipf("auth postgres unavailable: %v", err)
	}
	defer pool.Close()

	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	svc := auth.NewService(pool, authn.NewPasswordHasher(4), authn.NewSigner(priv, "dev-1", 15*time.Minute))
	verifier := authn.NewVerifier(pub)

	email := "alice-" + time.Now().Format("150405.000000") + "@example.com"
	pair1, err := svc.Register(ctx, email, "StrongPass#2026")
	if err != nil {
		t.Fatalf("register: %v", err)
	}
	caller, err := verifier.Verify(pair1.AccessToken)
	if err != nil || caller.UserID != pair1.User.ID {
		t.Fatalf("token verify failed: %v", err)
	}

	// Duplicate register -> 409
	if _, err := svc.Register(ctx, email, "StrongPass#2026"); err == nil {
		t.Fatal("expected duplicate email error")
	}

	// Rotate R1 -> R2
	pair2, err := svc.Refresh(ctx, pair1.RefreshToken)
	if err != nil {
		t.Fatalf("refresh R1->R2: %v", err)
	}
	if pair2.RefreshToken == pair1.RefreshToken {
		t.Fatal("refresh token did not rotate")
	}

	// Replay stolen R1 -> must fail AND revoke entire family_id (including R2!)
	if _, err := svc.Refresh(ctx, pair1.RefreshToken); err == nil {
		t.Fatal("expected replay of rotated R1 to fail")
	}
	if _, err := svc.Refresh(ctx, pair2.RefreshToken); err == nil {
		t.Fatal("expected R2 in compromised family_id to ALSO fail after R1 replay")
	}

	// Fresh login still works & logout revokes
	pair3, err := svc.Login(ctx, email, "StrongPass#2026")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if err := svc.Logout(ctx, pair3.RefreshToken); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.Refresh(ctx, pair3.RefreshToken); err == nil {
		t.Fatal("expected refresh after logout to fail")
	}
}
