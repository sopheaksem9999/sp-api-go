package webhooks_test

import (
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/webhooks"
)

// The fixtures below were produced by PHP 8.4:
//
//	$json = json_encode($payload);            // default flags
//	hash_hmac('sha256', $json, $secret);
//
// DispatchWebhookJob signs json_encode($payload) and POSTs the same bytes
// (Laravel's Http::post json-encodes with the same defaults), so the receiver's
// verifyWebhook(rawBody, X-Webhook-Signature, secret) passes on the exact bytes.
const (
	phpBody = `{"id":42,"name":"Caf\u00e9 \/ \u00dcn\u00ef","url":"https:\/\/x.test\/a?b=1&c=2","price":10.5,"qty":3,"ratio":0.1,"big":1.0e+25,"active":true,"note":null,"tags":["a","b\/c"],"meta":{"k":"\u00e9","n":[]},"emoji":"\ud83d\ude00","quote":"say \"hi\"\n"}`
	phpSig  = "e96d72d04c8e5570cd61b6fd1369de07dc5f9d4adccc129edcae4ad4683471f0"
	phpSec  = "whsec_test_secret_123"
	plain   = `{"id":7,"name":"plain"}`
	plainSg = "5a1529fcab779e4d682f115a7eb0cf5b94e6789ef09b1d503ecc3c6f8388feea"
)

func TestSignMatchesPHPHashHmac(t *testing.T) {
	if got := webhooks.Sign([]byte(phpBody), phpSec); got != phpSig {
		t.Fatalf("signature %s, PHP says %s", got, phpSig)
	}
	if got := webhooks.Sign([]byte(plain), "another-secret"); got != plainSg {
		t.Fatalf("signature %s, PHP says %s", got, plainSg)
	}
	if webhooks.Sign([]byte(plain), "other") == plainSg {
		t.Fatal("the secret must key the signature")
	}
}

func TestEncodePHPJSONProducesPHPBytes(t *testing.T) {
	payload := map[string]any{
		"id": int64(42), "name": "Caf\u00e9 / Ünï", "url": "https://x.test/a?b=1&c=2", "price": 10.5, "qty": 3, "ratio": 0.1,
		"big": 1e25, "active": true, "note": nil, "tags": []any{"a", "b/c"},
		"meta": map[string]any{"k": "é", "n": []any{}}, "emoji": "😀", "quote": "say \"hi\"\n",
	}
	order := []string{"id", "name", "url", "price", "qty", "ratio", "big", "active", "note", "tags", "meta", "emoji", "quote"}
	got, err := webhooks.EncodePHPJSON(payload, order)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != phpBody {
		t.Fatalf("bytes differ from PHP json_encode:\n got %s\nwant %s", got, phpBody)
	}
	if webhooks.Sign(got, phpSec) != phpSig {
		t.Fatal("the encoded bytes must verify against the PHP signature")
	}
	// keys not in the order list follow, alphabetically
	more, _ := webhooks.EncodePHPJSON(map[string]any{"b": 1, "a": 2, "id": 3}, []string{"id"})
	if string(more) != `{"id":3,"a":2,"b":1}` {
		t.Fatalf("unlisted keys must follow alphabetically: %s", more)
	}
}
