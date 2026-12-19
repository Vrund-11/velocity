package idempotency_test

import (
	"os"
	"testing"

	"github.com/vrundupadhyay/payments/internal/platform/testkit"
)

func TestMain(m *testing.M) {
	os.Exit(testkit.RunMain(m, testkit.MainOpts{
		PostgresServices: []string{"wallet"},
		Redis:            true,
	}))
}
