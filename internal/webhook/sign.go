package webhook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const MaxSignatureSkew = 5 * time.Minute

// Sign computes a Standard Webhooks HMAC-SHA256 signature ("v1,<base64>") over "<msgID>.<ts>.<body>".
func Sign(secret, msgID string, tsUnix int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = fmt.Fprintf(mac, "%s.%d.", msgID, tsUnix)
	_, _ = mac.Write(body)
	return "v1," + base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

// Verify checks Standard Webhooks signature headers using constant-time hmac.Equal within a 5m window.
func Verify(secret, msgID, tsHeader, sigHeader string, body []byte, now time.Time) error {
	if msgID == "" || tsHeader == "" || sigHeader == "" {
		return errors.New("missing webhook signature headers")
	}
	ts, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return errors.New("invalid webhook-timestamp")
	}
	skew := math.Abs(now.Sub(time.Unix(ts, 0)).Seconds())
	if skew > MaxSignatureSkew.Seconds() {
		return errors.New("webhook timestamp outside tolerance")
	}
	expected := Sign(secret, msgID, ts, body)
	for _, part := range strings.Fields(sigHeader) {
		if hmac.Equal([]byte(part), []byte(expected)) {
			return nil
		}
	}
	return errors.New("invalid webhook signature")
}
