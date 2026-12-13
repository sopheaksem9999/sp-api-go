package query

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"
)

// compoundPrefix marks a cursor that carries a sort value and a tie-breaking
// key. It is versioned so the encoding can change without misreading tokens
// that clients still hold (CursorPaginator::COMPOUND_PREFIX).
const compoundPrefix = "c1."

// EncodeToken builds a compound cursor: "c1." plus the unpadded base64url of
// {"v":value,"k":key}, with the JSON bytes PHP's json_encode would produce. A
// value PHP cannot encode (invalid UTF-8, an unsupported type) yields the plain
// value, as CursorPaginator::encode() does.
func EncodeToken(value, key any) string {
	v, vok := appendJSON(nil, value)
	k, kok := appendJSON(nil, key)
	if !vok || !kok {
		return plainString(value)
	}
	var body bytes.Buffer
	body.WriteString(`{"v":`)
	body.Write(v)
	body.WriteString(`,"k":`)
	body.Write(k)
	body.WriteByte('}')
	return compoundPrefix + base64.RawURLEncoding.EncodeToString(body.Bytes())
}

// DecodeToken splits a cursor into its value and key. Anything that is not a
// well-formed compound token, whatever the reason, comes back as the raw string
// with a nil key: PHP never errors here. Values are string, int64, float64,
// bool or nil.
func DecodeToken(raw string) (value, key any) {
	rest, ok := strings.CutPrefix(raw, compoundPrefix)
	if !ok {
		return raw, nil
	}
	binary, ok := phpBase64Decode(strings.NewReplacer("-", "+", "_", "/").Replace(rest))
	if !ok {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(binary))
	dec.UseNumber()
	if err := dec.Decode(&fields); err != nil || dec.More() {
		return raw, nil
	}
	rv, hasV := fields["v"]
	rk, hasK := fields["k"]
	if !hasV || !hasK {
		return raw, nil
	}
	v, vok := scalarFromJSON(rv)
	k, kok := scalarFromJSON(rk)
	if !vok || !kok {
		return raw, nil
	}
	return v, k
}

// scalarFromJSON reads a JSON scalar the way PHP's json_decode types it:
// integers that fit are int, every other number is float.
func scalarFromJSON(raw json.RawMessage) (any, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, false
	}
	switch x := v.(type) {
	case nil, string, bool:
		return x, true
	case json.Number:
		if i, err := strconv.ParseInt(x.String(), 10, 64); err == nil {
			return i, true
		}
		f, err := x.Float64()
		return f, err == nil
	}
	return nil, false // arrays and objects are not cursor values
}

// phpBase64Decode is base64_decode($s, true): whitespace is skipped, padding is
// optional but must be exact, and any other stray character fails.
func phpBase64Decode(s string) ([]byte, bool) {
	var clean strings.Builder
	padding, chars := 0, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '=':
			padding++
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '+', c == '/':
			if padding > 0 {
				return nil, false
			}
			clean.WriteByte(c)
			chars++
		default:
			return nil, false
		}
	}
	if chars%4 == 1 || (padding > 0 && (padding > 2 || (chars+padding)%4 != 0)) {
		return nil, false
	}
	out, err := base64.RawStdEncoding.DecodeString(clean.String())
	return out, err == nil
}

// EncodeJSONValue renders a scalar as PHP's json_encode would. It is exported
// for tests and for callers that build cursor-shaped JSON; unsupported types
// render as the empty string.
func EncodeJSONValue(value any) string {
	b, ok := appendJSON(nil, value)
	if !ok {
		return ""
	}
	return string(b)
}

func appendJSON(dst []byte, value any) ([]byte, bool) {
	switch v := value.(type) {
	case nil:
		return append(dst, "null"...), true
	case bool:
		return strconv.AppendBool(dst, v), true
	case string:
		return appendJSONString(dst, v)
	case int:
		return strconv.AppendInt(dst, int64(v), 10), true
	case int8:
		return strconv.AppendInt(dst, int64(v), 10), true
	case int16:
		return strconv.AppendInt(dst, int64(v), 10), true
	case int32:
		return strconv.AppendInt(dst, int64(v), 10), true
	case int64:
		return strconv.AppendInt(dst, v, 10), true
	case uint:
		return strconv.AppendUint(dst, uint64(v), 10), true
	case uint32:
		return strconv.AppendUint(dst, uint64(v), 10), true
	case uint64:
		return strconv.AppendUint(dst, v, 10), true
	case float32:
		return appendPHPFloat(dst, float64(v))
	case float64:
		return appendPHPFloat(dst, v)
	case json.Number:
		return append(dst, v.String()...), true
	}
	return dst, false
}

// appendPHPFloat formats like json_encode with serialize_precision = -1: the
// shortest round-trip digits, positional for exponents -4..16 and scientific
// ("1.0e+25", "1.5e-7") outside that.
func appendPHPFloat(dst []byte, f float64) ([]byte, bool) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return dst, false // PHP: json_encode fails
	}
	sci := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, expText, _ := strings.Cut(sci, "e")
	exp, _ := strconv.Atoi(expText)
	if exp >= -4 && exp < 17 {
		return strconv.AppendFloat(dst, f, 'f', -1, 64), true
	}
	if !strings.Contains(mantissa, ".") {
		mantissa += ".0"
	}
	sign := "+"
	if exp < 0 {
		sign, exp = "-", -exp
	}
	return append(dst, mantissa+"e"+sign+strconv.Itoa(exp)...), true
}

// appendJSONString escapes like json_encode's defaults: "/" as "\/", every
// non-ASCII code point as \uXXXX (surrogate pairs above the BMP, lowercase
// hex), and <, >, &, ' left alone. Invalid UTF-8 fails, as in PHP.
func appendJSONString(dst []byte, s string) ([]byte, bool) {
	if !utf8.ValidString(s) {
		return dst, false
	}
	const hex = "0123456789abcdef"
	dst = append(dst, '"')
	for _, r := range s {
		switch {
		case r == '"':
			dst = append(dst, `\"`...)
		case r == '\\':
			dst = append(dst, `\\`...)
		case r == '/':
			dst = append(dst, `\/`...)
		case r == '\b':
			dst = append(dst, `\b`...)
		case r == '\f':
			dst = append(dst, `\f`...)
		case r == '\n':
			dst = append(dst, `\n`...)
		case r == '\r':
			dst = append(dst, `\r`...)
		case r == '\t':
			dst = append(dst, `\t`...)
		case r < 0x20:
			dst = append(dst, '\\', 'u', '0', '0', hex[r>>4], hex[r&0xf])
		case r < 0x80:
			dst = append(dst, byte(r))
		case r < 0x10000:
			dst = appendU(dst, uint16(r))
		default:
			r -= 0x10000
			dst = appendU(dst, uint16(0xd800+(r>>10)))
			dst = appendU(dst, uint16(0xdc00+(r&0x3ff)))
		}
	}
	return append(dst, '"'), true
}

func appendU(dst []byte, u uint16) []byte {
	const hex = "0123456789abcdef"
	return append(dst, '\\', 'u', hex[u>>12], hex[u>>8&0xf], hex[u>>4&0xf], hex[u&0xf])
}

// plainString is PHP's (string) cast for a cursor value.
func plainString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case float64:
		b, _ := appendPHPFloat(nil, x)
		return string(b)
	case bool:
		if x {
			return "1"
		}
		return ""
	}
	return fmt.Sprint(v)
}
