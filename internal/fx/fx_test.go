package fx_test

import (
	"testing"

	"github.com/vrundupadhyay/payments/internal/fx"
)

func TestQuoteMathDirectedRounding(t *testing.T) {
	// 333 cents USD -> EUR at 0.92 (9200000000) with 50 bps fee:
	// fee = ceil(333 * 50 / 10000) = ceil(1.665) = 2
	// net = 331
	// payout = floor(331 * 0.92) = floor(304.52) = 304
	res, err := fx.QuoteMath(333, "USD", "EUR", 9200000000, 50)
	if err != nil {
		t.Fatalf("QuoteMath: %v", err)
	}
	if res.FeeAmount != 2 || res.NetSourceAmount != 331 || res.TargetAmount != 304 {
		t.Fatalf("got %+v, want fee=2 net=331 target=304", res)
	}

	// Cross-exponent: 100 cents ($1.00 USD, scale 2) -> JPY (scale 0) at 150.00 (1500000000000) with 50 bps:
	// fee = ceil(0.5) = 1, net = 99 cents -> floor(99 * 150 / 100) = floor(148.5) = 148 JPY
	jpyRes, err := fx.QuoteMath(100, "USD", "JPY", 1500000000000, 50)
	if err != nil {
		t.Fatalf("QuoteMath JPY: %v", err)
	}
	if jpyRes.FeeAmount != 1 || jpyRes.NetSourceAmount != 99 || jpyRes.TargetAmount != 148 {
		t.Fatalf("JPY got %+v, want fee=1 net=99 target=148", jpyRes)
	}
}
