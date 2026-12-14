// Package audit records create, update and delete events in sp_audit_logs
// (PHP AuditLogJob / AuditLogService).
//
// The sink turns each committed RecordMutated into a WriteJob on the queue; the
// job writes the row. Because the sink runs after the write's outermost commit,
// a rolled-back write leaves no entry (PHP: ShouldQueueAfterCommit).
package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/str"

	"github.com/sopheaksem9999/sp-api-go/crud"
	"github.com/sopheaksem9999/sp-api-go/query"
)

// Table is the audit table's name (PHP `audit_log_model`).
const Table = "sp_audit_logs"

// recapMaxFields is PHP `audit.recap_max_fields`.
const recapMaxFields = 6

// subjectFields are PHP `audit.subject_fields`.
var subjectFields = []string{"name", "title", "ref_number", "account_name", "entity"}

// WriteJob writes one audit row.
type WriteJob struct {
	Event    string         `json:"event"`
	Table    string         `json:"table"`
	EntityID string         `json:"entity_id"`
	Old      map[string]any `json:"old,omitempty"`
	New      map[string]any `json:"new,omitempty"`
	// Excluded are the attributes left out of the row's diffs and recap (they were
	// already removed from Old and New; kept for the recap's own filter).
	Excluded []string `json:"excluded,omitempty"`
	TenantID string   `json:"tenant_id,omitempty"`
	UserID   string   `json:"user_id,omitempty"`
	// TenantColumn is the tenant column of the audit table; empty when tenancy is
	// off (PHP only writes it with record.enable_tenant_id).
	TenantColumn string `json:"tenant_column,omitempty"`
	// UUIDKeys makes the job generate the row's id (record.id_type = uuid).
	UUIDKeys bool `json:"uuid_keys,omitempty"`
	// IPAddress, UserAgent and RequestID are the request that made the change.
	IPAddress string `json:"ip_address,omitempty"`
	UserAgent string `json:"user_agent,omitempty"`
	RequestID string `json:"request_id,omitempty"`
}

// JobName is the queue name of the job.
func (WriteJob) JobName() string { return "sp-api.audit.write" }

// JobOptions are PHP's $tries = 3 and $timeout = 60.
func (WriteJob) JobOptions() queue.Options {
	return queue.Options{Tries: 3, Timeout: 60 * time.Second}
}

// Handle writes the row. Failures are returned so the queue retries.
func (j WriteJob) Handle(ctx context.Context) error {
	values := j.row(ctx)
	types, err := crud.ReadColumnTypes(ctx, Table)
	if err != nil {
		return err
	}
	typed := make(db.Values, len(values))
	for col, v := range values {
		typed[col] = query.Typed(types[col], v)
	}
	if err := db.Table(Table).Insert(ctx, typed); err != nil {
		slog.ErrorContext(ctx, "sp-api: failed to write an audit log", "table", j.Table, "event", j.Event, "error", err.Error())
		return err
	}
	return nil
}

func (j WriteJob) row(ctx context.Context) map[string]any {
	now := date.Now(ctx).UTC()
	changed := changedFields(j.Old, j.New)
	title := generateLabel(j.Event) + " " + generateLabel(j.Table)
	source := j.New
	if len(source) == 0 {
		source = j.Old
	}
	subject := subjectOf(source)
	if subject == "" {
		subject = generateLabel(j.Table)
		if j.EntityID != "" {
			subject += " #" + j.EntityID
		}
	}
	values := map[string]any{
		"title": title, "subject": subject, "recap": j.recap(title, changed),
		"entity_type": j.Table, "entity_name": j.Table, "entity_id": nullable(j.EntityID),
		"user_id": nullable(j.UserID), "event": j.Event,
		"old_data": jsonOrNil(j.Old), "new_data": jsonOrNil(j.New),
		"metadata":   jsonOrNil(j.metadata(now, changed)),
		"ip_address": nullable(j.IPAddress), "user_agent": nullable(j.UserAgent), "request_id": nullable(j.RequestID),
		"created_at": now, "updated_at": now,
	}
	if j.TenantColumn != "" {
		values[j.TenantColumn] = nullable(j.TenantID)
	}
	if j.UUIDKeys {
		values["id"] = str.UUID7()
	}
	return values
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

func jsonOrNil(v any) any {
	switch m := v.(type) {
	case map[string]any:
		if m == nil {
			return nil
		}
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return string(raw)
}

// metadata is PHP getAuditMetadata without the previous-entry lookups: every
// field is reported as its first change.
func (j WriteJob) metadata(now time.Time, changed []string) map[string]any {
	fields := map[string]any{}
	for _, f := range changed {
		oldV, newV := j.Old[f], j.New[f]
		fields[f] = map[string]any{
			"old_value": oldV, "new_value": newV,
			"data_type": dataType(oldV, newV), "change_type": changeType(oldV, newV),
			"changed_at": now.Format("2006-01-02T15:04:05.000Z"), "previous_change": nil,
			"change_count": 1, "previous_user": nil,
		}
	}
	return map[string]any{
		"field_changes": fields,
		"change_summary": map[string]any{
			"total_fields_changed": len(changed), "change_type": j.Event,
			"user_agent": orUnknown(j.UserAgent), "ip_address": orUnknown(j.IPAddress), "session_id": nil,
		},
		"user_id": nullable(j.UserID), "user_name": "Unknown",
	}
}

func dataType(oldV, newV any) string {
	v := newV
	if v == nil {
		v = oldV
	}
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "integer"
	case float32, float64:
		return "float"
	case []any, []map[string]any:
		return "array"
	case map[string]any:
		return "object"
	}
	return "string"
}

func changeType(oldV, newV any) string {
	switch {
	case oldV == nil && newV != nil:
		return "created"
	case oldV != nil && newV == nil:
		return "deleted"
	case oldV != nil && newV != nil:
		return "updated"
	}
	return "unchanged"
}

// recap is PHP generateRecap: "Created Orders", "Deleted Orders", and for an
// update the scalar fields that changed.
func (j WriteJob) recap(title string, changed []string) string {
	if j.Event != "updated" {
		return title
	}
	excluded := map[string]bool{"id": true, "created_at": true, "updated_at": true, "deleted_at": true}
	for _, e := range j.Excluded {
		excluded[e] = true
	}
	var labels []string
	for _, f := range changed {
		oldV, newV := j.Old[f], j.New[f]
		if excluded[f] || oldV == nil || isComposite(oldV) || isComposite(newV) {
			continue
		}
		if l := generateLabel(f); !contains(labels, l) {
			labels = append(labels, l)
		}
	}
	if len(labels) == 0 {
		return title
	}
	if len(labels) > recapMaxFields {
		more := len(labels) - recapMaxFields
		labels = append(labels[:recapMaxFields], fmt.Sprintf("and %d more", more))
	}
	return title + ": " + strings.Join(labels, ", ")
}

func isComposite(v any) bool {
	switch v.(type) {
	case map[string]any, []any, []map[string]any:
		return true
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func subjectOf(data map[string]any) string {
	for _, f := range subjectFields {
		if v, ok := data[f]; ok && v != nil {
			return generateLabel(fmt.Sprint(v))
		}
	}
	return ""
}

var (
	delimiters = regexp.MustCompile(`[_\-]+`)
	camelBreak = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	acronym    = regexp.MustCompile(`([A-Z]+)([A-Z][a-z0-9])`)
)

// generateLabel is PHP AuditLogService::generateLabel: words split on `_`, `-`
// and camelCase, each with an upper-case first letter.
func generateLabel(name string) string {
	n := delimiters.ReplaceAllString(name, " ")
	n = camelBreak.ReplaceAllString(n, "$1 $2")
	n = acronym.ReplaceAllString(n, "$1 $2")
	words := strings.Fields(n)
	for i, w := range words {
		w = strings.ToLower(w)
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}
