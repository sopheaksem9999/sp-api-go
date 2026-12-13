// Package webhooks delivers signed HTTP callbacks for record events.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Header names of a delivery (PHP DispatchWebhookJob).
const (
	EventHeader     = "X-Webhook-Event"
	SignatureHeader = "X-Webhook-Signature"
)

// Sign is the signature header value of body: the lowercase hex HMAC-SHA256,
// exactly PHP's hash_hmac('sha256', $json, $secret). There is no prefix and no
// timestamp.
func Sign(body []byte, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
