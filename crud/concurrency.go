package crud

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/sopheaksem9999/sp-api-go/envelope"
)

// ExpectedVersion is the version a client claims to have read. Set is false
// when the request carries no usable claim (no check is made).
type ExpectedVersion struct {
	Set   bool
	Value int64
}

var strongETag = regexp.MustCompile(`^"(\d+)"$`)

// ResolveExpectedVersion combines the `If-Match` header with the body's
// `expected_version` (or its `_version` alias), PHP's payloadWithIfMatch:
//
//   - a header that is neither empty, `*`, nor one strong ETag of the form
//     "3" is 412, even when the body carries a valid version;
//   - a valid body version wins over a valid header;
//   - `*` and a missing header add no check;
//   - a body version that is not a whole number is 422.
func ResolveExpectedVersion(ifMatchHeader string, bodyExpectedVersion any) (ExpectedVersion, *envelope.Error) {
	header := strings.TrimSpace(ifMatchHeader)
	var fromHeader ExpectedVersion
	if header != "" && header != "*" {
		m := strongETag.FindStringSubmatch(header)
		if m == nil {
			return ExpectedVersion{}, malformedIfMatch()
		}
		n, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return ExpectedVersion{}, malformedIfMatch()
		}
		fromHeader = ExpectedVersion{Set: true, Value: n}
	}
	if bodyExpectedVersion != nil {
		n, ok := wholeNumber(bodyExpectedVersion)
		if !ok {
			return ExpectedVersion{}, envelope.NewError(http.StatusUnprocessableEntity, envelope.InvalidRequest, "expected_version must be a whole number.")
		}
		return ExpectedVersion{Set: true, Value: n}, nil
	}
	return fromHeader, nil
}

func malformedIfMatch() *envelope.Error {
	return envelope.NewError(http.StatusPreconditionFailed, envelope.GeneralError,
		`If-Match must be one strong ETag of the form "3" (the version you read), or *.`)
}

// wholeNumber reads an int, a json.Number integer or a digit string.
func wholeNumber(v any) (int64, bool) {
	switch n := v.(type) {
	case int:
		return int64(n), true
	case int64:
		return n, true
	case float64:
		if n == float64(int64(n)) {
			return int64(n), true
		}
	case json.Number:
		i, err := strconv.ParseInt(n.String(), 10, 64)
		return i, err == nil
	case string:
		if n != "" && strings.Trim(n, "0123456789") == "" {
			i, err := strconv.ParseInt(n, 10, 64)
			return i, err == nil
		}
	}
	return 0, false
}

// versionConflict is the 409 / 10016 for a stale version; current is the
// stored record, already sanitized.
func versionConflict(table string, current map[string]any) *envelope.Error {
	if current == nil {
		current = map[string]any{}
	}
	err := envelope.NewVersionConflict(current)
	err.Message = "The " + table + " record was changed by someone else. Reload it and try again."
	return err
}
