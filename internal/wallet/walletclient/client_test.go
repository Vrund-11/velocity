package walletclient_test

import (
	"testing"

	"github.com/vrundupadhyay/payments/internal/wallet/walletclient"
)

func TestOnlyIdempotentReadsRetry(t *testing.T) {
	shouldRetry := []string{
		"/wallet.v1.WalletService/GetWallet",
		"/wallet.v1.WalletService/GetBalance",
		"/wallet.v1.WalletService/GetEntries",
	}
	for _, m := range shouldRetry {
		if !walletclient.IsRetryableReadMethod(m) {
			t.Fatalf("expected %s to be retryable", m)
		}
	}
	mustNeverRetry := []string{
		"/wallet.v1.WalletService/CreateWallet",
		"/wallet.v1.WalletService/Deposit",
		"/wallet.v1.WalletService/Transfer",
	}
	for _, m := range mustNeverRetry {
		if walletclient.IsRetryableReadMethod(m) {
			t.Fatalf("mutating RPC %s must NEVER retry blindly", m)
		}
	}
}
