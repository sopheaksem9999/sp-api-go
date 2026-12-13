package attachments

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/web"
)

// input is a request body, whether JSON or a form: every value is kept as
// text, and `file` as the upload.
type input struct {
	vals map[string]any
	file *web.Upload
}

type formBody struct {
	File               *web.Upload `json:"file"`
	Key                string      `json:"key"`
	UploadToken        string      `json:"upload_token"`
	UploadID           string      `json:"upload_id"`
	ExpiresAt          string      `json:"expires_at"`
	Filename           string      `json:"filename"`
	ContentType        string      `json:"content_type"`
	Visibility         string      `json:"visibility"`
	FolderID           string      `json:"folder_id"`
	RecordType         string      `json:"record_type"`
	RecordID           string      `json:"record_id"`
	CollectionName     string      `json:"collection_name"`
	ReplaceOld         string      `json:"replace_old"`
	AsTemp             string      `json:"as_temp"`
	Title              string      `json:"title"`
	Caption            string      `json:"caption"`
	TempTimeoutMinutes string      `json:"temp_timeout_minutes"`
	TempTimeoutAt      string      `json:"temp_timeout_at"`
	SizeName           string      `json:"size_name"`
	W                  string      `json:"w"`
	H                  string      `json:"h"`
	Fit                string      `json:"fit"`
	AttachmentID       string      `json:"attachment_id"`
	PartNumber         string      `json:"part_number"`
}

// readInput reads the JSON or form body. A malformed JSON body is an error the
// caller renders as 422.
func readInput(r *web.Request) (*input, error) {
	in := &input{vals: map[string]any{}}
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.Contains(ct, "json") {
		if peek, err := r.PeekBody(1); err == nil && len(peek) == 0 {
			return in, nil
		}
		var raw json.RawMessage
		if err := r.JSONInto(&raw); err != nil {
			return nil, err
		}
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("the body is not an object")
		}
		in.vals = m
		return in, nil
	}
	var f formBody
	if err := r.BindInto(&f); err != nil {
		return nil, err
	}
	in.file = f.File
	for k, v := range map[string]string{
		"key": f.Key, "upload_token": f.UploadToken, "upload_id": f.UploadID, "expires_at": f.ExpiresAt,
		"filename": f.Filename, "content_type": f.ContentType, "visibility": f.Visibility, "folder_id": f.FolderID,
		"record_type": f.RecordType, "record_id": f.RecordID, "collection_name": f.CollectionName,
		"replace_old": f.ReplaceOld, "as_temp": f.AsTemp, "title": f.Title, "caption": f.Caption,
		"temp_timeout_minutes": f.TempTimeoutMinutes, "temp_timeout_at": f.TempTimeoutAt,
		"size_name": f.SizeName, "w": f.W, "h": f.H, "fit": f.Fit, "attachment_id": f.AttachmentID,
		"part_number": f.PartNumber,
	} {
		if v != "" {
			in.vals[k] = v
		}
	}
	return in, nil
}

// has says the key carries a value (null and "" count as absent).
func (in *input) has(key string) bool {
	v, ok := in.vals[key]
	if !ok || v == nil {
		return false
	}
	s, isStr := v.(string)
	return !isStr || s != ""
}

// text is the value as text; a number or boolean is formatted, anything else is "".
func (in *input) text(key string) string {
	switch v := in.vals[key].(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// flag is PHP normalizeBooleanInputs: 1, true, on, yes (any case) are true.
func (in *input) flag(key string) bool {
	switch strings.ToLower(strings.TrimSpace(in.text(key))) {
	case "1", "true", "on", "yes":
		return true
	}
	return false
}

// problems collects validation messages by field.
type problems map[string][]string

func (p problems) add(field, msg string) { p[field] = append(p[field], msg) }

func (in *input) str(p problems, key string, max int, required bool) string {
	v, ok := in.vals[key]
	if !ok || v == nil || v == "" {
		if required {
			p.add(key, "The "+key+" field is required.")
		}
		return ""
	}
	s, isStr := v.(string)
	if !isStr {
		p.add(key, "The "+key+" field must be a string.")
		return ""
	}
	if max > 0 && len([]rune(s)) > max {
		p.add(key, "The "+key+" field must not be greater than "+strconv.Itoa(max)+" characters.")
	}
	return s
}

// integer reads an integer within [lo, hi] (hi 0: no upper bound).
func (in *input) integer(p problems, key string, lo, hi int64, required bool) (int64, bool) {
	if !in.has(key) {
		if required {
			p.add(key, "The "+key+" field is required.")
		}
		return 0, false
	}
	n, err := strconv.ParseInt(strings.TrimSpace(in.text(key)), 10, 64)
	if err != nil {
		p.add(key, "The "+key+" field must be an integer.")
		return 0, false
	}
	if n < lo {
		p.add(key, "The "+key+" field must be at least "+strconv.FormatInt(lo, 10)+".")
	}
	if hi > 0 && n > hi {
		p.add(key, "The "+key+" field must not be greater than "+strconv.FormatInt(hi, 10)+".")
	}
	return n, true
}

func (in *input) oneOf(p problems, key string, required bool, allowed ...string) string {
	if !in.has(key) {
		if required {
			p.add(key, "The "+key+" field is required.")
		}
		return ""
	}
	s := in.text(key)
	for _, a := range allowed {
		if s == a {
			return s
		}
	}
	p.add(key, "The selected "+key+" is invalid.")
	return ""
}

// date reads an optional date: RFC 3339, `YYYY-MM-DD HH:MM:SS` (UTC) or `YYYY-MM-DD`.
func (in *input) date(p problems, key string) *time.Time {
	if !in.has(key) {
		return nil
	}
	s := strings.TrimSpace(in.text(key))
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	p.add(key, "The "+key+" field must be a valid date.")
	return nil
}

func (p problems) err() *Error {
	if len(p) == 0 {
		return nil
	}
	e := errInvalid("Validation failed")
	e.Fields = p
	return e
}
