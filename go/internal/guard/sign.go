package guard

// Webhook signatures (modules/messaging/webhooks.ts hmacHex and sameHex), here because both the payment providers' webhooks and Meta's use them: the hex HMAC-SHA256 of the raw
// body, compared in constant time.

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
)

// HMACHex is the hex HMAC-SHA256 of a raw body: how Meta and most payment providers sign a webhook.
func HMACHex(rawBody []byte, secret string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(rawBody)
	return hex.EncodeToString(m.Sum(nil))
}

// SameHex compares two hex strings in constant time. A missing, short, long or non-hex value is simply false (`given` is nil when the header was absent).
func SameHex(expected string, given *string) bool {
	if given == nil || len(*given) != len(expected) {
		return false
	}
	a, errA := hex.DecodeString(expected)
	b, errB := hex.DecodeString(*given)
	return errA == nil && errB == nil && subtle.ConstantTimeCompare(a, b) == 1
}
