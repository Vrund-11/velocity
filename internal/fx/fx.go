package fx

import (
	"errors"
	"fmt"
	"math/big"
)

var currencyScales = map[string]int{
	"USD": 2,
	"EUR": 2,
	"GBP": 2,
	"JPY": 0,
}

// CurrencyScale returns the ISO 4217 decimal exponent (minor units per major unit).
func CurrencyScale(cur string) (int, bool) {
	s, ok := currencyScales[cur]
	return s, ok
}

type Result struct {
	SourceAmount    int64
	FeeAmount       int64
	NetSourceAmount int64
	TargetAmount    int64
}

var tenPow10 = new(big.Int).Exp(big.NewInt(10), big.NewInt(10), nil)

// QuoteMath calculates exact integer FX conversion using math/big directed rounding:
// customer fee is rounded up (ceil) and customer payout is rounded down (floor).
func QuoteMath(amountMinor int64, fromCur, toCur string, rateScaled int64, feeBps int32) (Result, error) {
	if amountMinor <= 0 {
		return Result{}, errors.New("amount must be positive")
	}
	if fromCur == toCur {
		return Result{}, errors.New("from_currency and to_currency must differ")
	}
	if rateScaled <= 0 {
		return Result{}, errors.New("rate_scaled must be positive")
	}
	if feeBps < 0 || feeBps >= 10000 {
		return Result{}, errors.New("invalid fee_bps")
	}
	fromScale, ok1 := CurrencyScale(fromCur)
	toScale, ok2 := CurrencyScale(toCur)
	if !ok1 || !ok2 {
		return Result{}, fmt.Errorf("unsupported currency pair %s/%s", fromCur, toCur)
	}

	// ceil(amountMinor * feeBps / 10000)
	amt := big.NewInt(amountMinor)
	bps := big.NewInt(int64(feeBps))
	feeNum := new(big.Int).Mul(amt, bps)
	feeNum.Add(feeNum, big.NewInt(9999))
	fee := new(big.Int).Div(feeNum, big.NewInt(10000))

	net := new(big.Int).Sub(amt, fee)
	if net.Sign() <= 0 {
		return Result{}, errors.New("amount too small after fee")
	}

	// floor(net * rateScaled * 10^toScale / (10^fromScale * 10^10))
	num := new(big.Int).Mul(net, big.NewInt(rateScaled))
	if toScale > 0 {
		num.Mul(num, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(toScale)), nil))
	}
	den := new(big.Int).Set(tenPow10)
	if fromScale > 0 {
		den.Mul(den, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(fromScale)), nil))
	}
	target := new(big.Int).Div(num, den)
	if target.Sign() <= 0 || !target.IsInt64() {
		return Result{}, errors.New("converted target amount underflows or overflows")
	}

	return Result{
		SourceAmount:    amountMinor,
		FeeAmount:       fee.Int64(),
		NetSourceAmount: net.Int64(),
		TargetAmount:    target.Int64(),
	}, nil
}
