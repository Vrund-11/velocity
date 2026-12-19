package wallet_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/vrundupadhyay/payments/internal/wallet"
)

func FuzzDecodeCursor(f *testing.F) {
	f.Add("")
	f.Add(wallet.EncodeCursor(1))
	f.Add(wallet.EncodeCursor(987654321))
	f.Add("not-valid-base64!!!")
	f.Add(base64.RawURLEncoding.EncodeToString([]byte("-42")))
	f.Add(base64.RawURLEncoding.EncodeToString([]byte("0")))
	f.Add("\xff\xfe\xfd")
	f.Add(strings.Repeat("A", 2048))

	f.Fuzz(func(t *testing.T, cursor string) {
		id, err := wallet.DecodeCursor(cursor)
		if err == nil && cursor != "" && id <= 0 {
			t.Fatalf("expected positive id for non-empty cursor %q, got %d", cursor, id)
		}
		if len(cursor) > 1024 && err == nil {
			t.Fatalf("expected error for oversized cursor length %d", len(cursor))
		}
	})
}
