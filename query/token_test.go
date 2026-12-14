package query_test

import (
	"math"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/query"
)

// Golden tokens were produced by PHP 8.4:
//
//	'c1.' . rtrim(strtr(base64_encode(json_encode(['v' => $v, 'k' => $k])), '+/', '-_'), '=')
//
// i.e. CursorPaginator::encode(), with PHP's default json_encode flags.
var goldenTokens = []struct {
	name  string
	v, k  any
	token string
}{
	{"int", int64(1700000000), int64(1025), "c1.eyJ2IjoxNzAwMDAwMDAwLCJrIjoxMDI1fQ"},
	{"uuid", "0190d1c2-7f3a-7c11-9a5e-3b1f2c4d5e6f", "0190d1c2-7f3a-7c11-9a5e-3b1f2c4d5e70",
		"c1.eyJ2IjoiMDE5MGQxYzItN2YzYS03YzExLTlhNWUtM2IxZjJjNGQ1ZTZmIiwiayI6IjAxOTBkMWMyLTdmM2EtN2MxMS05YTVlLTNiMWYyYzRkNWU3MCJ9"},
	{"timestamp", "2026-12-01 10:00:00", int64(42), "c1.eyJ2IjoiMjAyNi0xMi0wMSAxMDowMDowMCIsImsiOjQyfQ"},
	{"timestamp with fraction", "2026-12-01 10:00:00.123456", int64(43), "c1.eyJ2IjoiMjAyNi0xMi0wMSAxMDowMDowMC4xMjM0NTYiLCJrIjo0M30"},
	{"slash, non-ASCII, astral, html and quotes", "a/b é 日本 😀 <&> \"q\" \\ ", "k/1",
		"c1.eyJ2IjoiYVwvYiBcdTAwZTkgXHU2NWU1XHU2NzJjIFx1ZDgzZFx1ZGUwMCA8Jj4gXCJxXCIgXFwgIiwiayI6ImtcLzEifQ"},
	{"plain strings", "plain", "x", "c1.eyJ2IjoicGxhaW4iLCJrIjoieCJ9"},
	{"float", 1.5, int64(7), "c1.eyJ2IjoxLjUsImsiOjd9"},
	{"integral float has no fraction", 2.0, int64(7), "c1.eyJ2IjoyLCJrIjo3fQ"},
	{"control characters", "tab\there\nnl\x01", int64(9), "c1.eyJ2IjoidGFiXHRoZXJlXG5ubFx1MDAwMSIsImsiOjl9"},
	{"max int64", int64(math.MaxInt64), int64(1), "c1.eyJ2Ijo5MjIzMzcyMDM2ODU0Nzc1ODA3LCJrIjoxfQ"},
}

func TestEncodeTokenMatchesPHPBytes(t *testing.T) {
	for _, tc := range goldenTokens {
		t.Run(tc.name, func(t *testing.T) {
			if got := query.EncodeToken(tc.v, tc.k); got != tc.token {
				t.Fatalf("EncodeToken = %q, want %q", got, tc.token)
			}
		})
	}
}

func TestDecodeTokenReadsPHPTokens(t *testing.T) {
	for _, tc := range goldenTokens {
		t.Run(tc.name, func(t *testing.T) {
			v, k := query.DecodeToken(tc.token)
			wantV := tc.v
			if f, ok := tc.v.(float64); ok && f == math.Trunc(f) {
				wantV = int64(f) // "2" is an int to PHP's json_decode, whatever it was before
			}
			if v != wantV || k != tc.k {
				t.Fatalf("DecodeToken = (%#v, %#v), want (%#v, %#v)", v, k, wantV, tc.k)
			}
			if again := query.EncodeToken(v, k); again != tc.token {
				t.Fatalf("re-encoded token = %q, want %q", again, tc.token)
			}
		})
	}
}

func TestDecodeTokenKeepsANullKey(t *testing.T) {
	// {"v":"v","k":null}: both keys exist, so it is a compound token with a null key.
	v, k := query.DecodeToken("c1.eyJ2IjoidiIsImsiOm51bGx9")
	if v != "v" || k != nil {
		t.Fatalf("got (%#v, %#v)", v, k)
	}
}

func TestDecodeTokenFallsBackToThePlainValue(t *testing.T) {
	for name, raw := range map[string]string{
		"no prefix":          "1025",
		"uuid":               "0190d1c2-7f3a-7c11-9a5e-3b1f2c4d5e6f",
		"wrong prefix":       "c2.eyJ2IjoxLCJrIjoyfQ",
		"bad base64":         "c1.!!!notbase64",
		"base64 of non-json": "c1.bm90IGpzb24",
		"json scalar":        "c1.MTI",        // 12
		"json list":          "c1.WzEsMl0",    // [1,2]
		"missing k":          "c1.eyJ2IjoxfQ", // {"v":1}
		"missing v":          "c1.eyJrIjoxfQ", // {"k":1}
		"empty":              "",
		"prefix only":        "c1.",
		"object value":       "c1.eyJ2Ijp7fSwiayI6MX0", // {"v":{},"k":1}
	} {
		t.Run(name, func(t *testing.T) {
			v, k := query.DecodeToken(raw)
			if v != raw || k != nil {
				t.Fatalf("got (%#v, %#v), want the raw value and a nil key", v, k)
			}
		})
	}
}

func TestDecodeTokenAcceptsPaddedAndStandardAlphabet(t *testing.T) {
	// PHP's strict base64_decode takes padding, the standard alphabet and
	// whitespace, because the token goes through strtr('-_', '+/') only.
	v, k := query.DecodeToken("c1.eyJ2IjoicGxhaW4iLCJrIjoieCJ9")
	if v != "plain" || k != "x" {
		t.Fatalf("unpadded: got (%#v, %#v)", v, k)
	}
	v, k = query.DecodeToken("c1.eyJ2IjoyLCJrIjo3fQ==")
	if v != int64(2) || k != int64(7) {
		t.Fatalf("padded: got (%#v, %#v)", v, k)
	}
}

func TestEncodeTokenFloatsFollowPHP(t *testing.T) {
	tenth, fifth := 0.1, 0.2
	for _, tc := range []struct {
		in   float64
		want string // PHP json_encode output of the number
	}{
		{1e15, "1000000000000000"},
		{1e16, "10000000000000000"},
		{0.0001, "0.0001"},
		{0.00001, "1.0e-5"},
		{1.5e-7, "1.5e-7"},
		{1e25, "1.0e+25"},
		{tenth + fifth, "0.30000000000000004"},
		{-2.5, "-2.5"},
		{100, "100"},
	} {
		got := query.EncodeJSONValue(tc.in)
		if got != tc.want {
			t.Errorf("EncodeJSONValue(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestEncodeTokenWithInvalidUTF8FallsBackToTheValue(t *testing.T) {
	// PHP: json_encode fails on invalid UTF-8, encode() returns (string) $cursorValue.
	if got := query.EncodeToken("bad\xff", int64(1)); got != "bad\xff" {
		t.Fatalf("got %q", got)
	}
}
