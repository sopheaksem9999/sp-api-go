package webhooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/sopheaksem9999/sp-api-go/query"
)

// EncodePHPJSON encodes v the way PHP's json_encode does with default flags:
// "/" escaped, non-ASCII as \uXXXX, PHP float formatting, an empty list as [].
// order lists the top-level keys of a map first, in that order; the others
// follow alphabetically (nested maps are always alphabetical).
func EncodePHPJSON(v any, order []string) ([]byte, error) {
	return encode(nil, v, order)
}

func encode(dst []byte, v any, order []string) ([]byte, error) {
	switch x := v.(type) {
	case map[string]any:
		dst = append(dst, '{')
		first := true
		for _, k := range orderedKeys(x, order) {
			if !first {
				dst = append(dst, ',')
			}
			first = false
			key := query.EncodeJSONValue(k)
			if key == "" {
				return nil, fmt.Errorf("webhooks: key %q is not valid UTF-8", k)
			}
			dst = append(dst, key...)
			dst = append(dst, ':')
			var err error
			if dst, err = encode(dst, x[k], nil); err != nil {
				return nil, err
			}
		}
		return append(dst, '}'), nil
	case []any:
		dst = append(dst, '[')
		for i, e := range x {
			if i > 0 {
				dst = append(dst, ',')
			}
			var err error
			if dst, err = encode(dst, e, nil); err != nil {
				return nil, err
			}
		}
		return append(dst, ']'), nil
	case []byte:
		return encode(dst, string(x), nil)
	}
	if s := query.EncodeJSONValue(v); s != "" {
		return append(dst, s...), nil
	}
	// time.Time, []map[string]any, json.RawMessage...: normalise through encoding/json
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("webhooks: cannot encode %T as JSON: %w", v, err)
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		return nil, err
	}
	if _, again := generic.(map[string]any); !again {
		if _, list := generic.([]any); !list && query.EncodeJSONValue(generic) == "" && generic != nil {
			return nil, fmt.Errorf("webhooks: cannot encode %T as JSON", v)
		}
	}
	return encode(dst, generic, nil)
}

func orderedKeys(m map[string]any, order []string) []string {
	seen := make(map[string]bool, len(m))
	keys := make([]string, 0, len(m))
	for _, k := range order {
		if _, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	rest := make([]string, 0, len(m)-len(keys))
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}
