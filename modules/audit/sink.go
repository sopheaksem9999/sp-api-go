package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strconv"

	"go.laravel.com/queue"

	"github.com/sopheaksem9999/sp-api-go/events"
	"github.com/sopheaksem9999/sp-api-go/schema"
)

// Options are the audit settings (PHP config/sp-audit.php).
type Options struct {
	ExcludedAttributes []string
	ExcludedEvents     []string
	DiffOnly           bool
	// TenantColumn is the tenant column of the audit table, "" when tenancy is off.
	TenantColumn string
	UUIDKeys     bool
	Queue        string
}

// Sink turns RecordMutated events into WriteJobs.
type Sink struct {
	opts   Options
	tables *schema.TableRegistry
}

// NewSink returns the sink. tables is used to find primary keys.
func NewSink(opts Options, tables *schema.TableRegistry) *Sink {
	return &Sink{opts: opts, tables: tables}
}

// Build is the job an event produces; false means the event is not audited:
// only created, updated and deleted events are (PHP audits those three), not
// the audit table itself, not an excluded event, and not an update that changed
// nothing but excluded attributes.
func (s *Sink) Build(e events.RecordMutated) (WriteJob, bool) {
	var event string
	switch e.Action {
	case events.Created, events.Updated, events.Deleted:
		event = string(e.Action)
	default:
		return WriteJob{}, false
	}
	if e.SkipAudit || e.Table == Table || slices.Contains(s.opts.ExcludedEvents, event) {
		return WriteJob{}, false
	}
	job := WriteJob{
		Event: event, Table: e.Table, TenantID: e.TenantID, UserID: e.ActorID,
		TenantColumn: s.opts.TenantColumn, UUIDKeys: s.opts.UUIDKeys, Excluded: s.opts.ExcludedAttributes,
	}
	switch e.Action {
	case events.Created:
		job.New = s.filter(e.Record)
		job.EntityID = s.entityID(e.Table, e.Record)
	case events.Deleted:
		job.Old = s.filter(e.Record)
		job.EntityID = s.entityID(e.Table, e.Record)
	case events.Updated:
		job.Old, job.New = s.filter(e.Before), s.filter(e.Record)
		job.EntityID = s.entityID(e.Table, e.Record)
		if len(changedFields(job.Old, job.New)) == 0 && (len(job.Old) > 0 || len(job.New) > 0) {
			return WriteJob{}, false
		}
		if s.opts.DiffOnly {
			job.Old, job.New = diffOnly(job.Old, job.New)
		}
	}
	if job.EntityID == "" && event != string(events.Created) {
		return WriteJob{}, false // PHP: an update or delete with no id is dropped
	}
	return job, true
}

// Handle queues the job of an event.
func (s *Sink) Handle(ctx context.Context, e events.RecordMutated) error {
	job, ok := s.Build(e)
	if !ok {
		return nil
	}
	info := events.RequestInfoFrom(ctx)
	job.IPAddress, job.UserAgent, job.RequestID = info.IP, info.UserAgent, info.RequestID
	var err error
	if s.opts.Queue != "" && s.opts.Queue != "default" {
		_, err = queue.OnQueue(s.opts.Queue).Dispatch(ctx, job)
	} else {
		_, err = queue.Dispatch(ctx, job)
	}
	return err
}

func (s *Sink) entityID(table string, record map[string]any) string {
	key := "id"
	if t, ok := s.tables.Get(table); ok {
		key = t.Key()
	}
	if v, ok := record[key]; ok && v != nil {
		return scalarString(v)
	}
	return ""
}

func scalarString(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case json.Number:
		return x.String()
	}
	return fmt.Sprint(v)
}

// filter drops the excluded attributes (PHP audit.excluded_attributes).
func (s *Sink) filter(row map[string]any) map[string]any {
	if row == nil {
		return nil
	}
	out := make(map[string]any, len(row))
	for k, v := range row {
		if !slices.Contains(s.opts.ExcludedAttributes, k) {
			out[k] = v
		}
	}
	return out
}

// diffOnly keeps the id and the changed fields (PHP audit.store_diff_only).
func diffOnly(old, new map[string]any) (map[string]any, map[string]any) {
	fo, fn := map[string]any{}, map[string]any{}
	if v, ok := old["id"]; ok {
		fo["id"] = v
	}
	if v, ok := new["id"]; ok {
		fn["id"] = v
	}
	for _, k := range changedFields(old, new) {
		if k == "id" {
			continue
		}
		if v, ok := old[k]; ok {
			fo[k] = v
		}
		if v, ok := new[k]; ok {
			fn[k] = v
		}
	}
	return fo, fn
}

// changedFields lists the keys whose values differ (PHP getChangedFields):
// numbers compare as numbers, composites by their JSON, the rest strictly.
func changedFields(old, new map[string]any) []string {
	seen := map[string]bool{}
	var keys []string
	for k := range old {
		seen[k] = true
		keys = append(keys, k)
	}
	for k := range new {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		if differs(old[k], new[k]) {
			out = append(out, k)
		}
	}
	return out
}

func differs(a, b any) bool {
	if a == nil && b == nil {
		return false
	}
	if a == nil || b == nil {
		return true
	}
	if fa, ok := asFloat(a); ok {
		if fb, ok := asFloat(b); ok {
			return fa != fb
		}
	}
	switch a.(type) {
	case map[string]any, []any, []map[string]any:
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		return string(ja) != string(jb)
	}
	return !reflect.DeepEqual(a, b)
}

func asFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}
