package config_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/vrundupadhyay/payments/internal/platform/config"
)

func TestLoaderCollectsAllErrors(t *testing.T) {
	t.Setenv("CFG_REQUIRED_A", "")
	t.Setenv("CFG_REQUIRED_B", "")
	t.Setenv("CFG_ENV", "staging")
	t.Setenv("CFG_PORT", "not-a-number")

	l := config.New()
	_ = l.Required("CFG_REQUIRED_A")
	_ = l.Required("CFG_REQUIRED_B")
	_ = l.OneOf("CFG_ENV", "dev", "dev", "prod")
	_ = config.Parse(l, "CFG_PORT", 8081, strconv.Atoi)
	got := l.String("CFG_OPT", "default-val")
	if got != "default-val" {
		t.Fatalf("String fallback = %q, want default-val", got)
	}

	err := l.Err()
	if err == nil {
		t.Fatal("expected combined error, got nil")
	}
	msg := err.Error()
	for _, want := range []string{"CFG_REQUIRED_A", "CFG_REQUIRED_B", "CFG_ENV", "CFG_PORT"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("error %q missing field %q", msg, want)
		}
	}
}
