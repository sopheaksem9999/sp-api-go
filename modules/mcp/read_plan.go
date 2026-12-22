package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

const readPlanName = "sp_api_run_plan"
const maxSafeInteger = 9007199254740991

var (
	planIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	planStepID     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]{0,31}$`)
	planToolName   = regexp.MustCompile(`^(list|read)_[A-Za-z_][A-Za-z0-9_]*$`)
	planSelection  = regexp.MustCompile(`^(\*|[A-Za-z_][A-Za-z0-9_]*)(,[ \t]*[A-Za-z_][A-Za-z0-9_]*)*$`)
	errInvalidPlan = errors.New("invalid read plan")
)

// ReadPlanSettings configures the optional, bounded Data MCP read planner.
type ReadPlanSettings struct {
	Enabled                                         bool
	Allowlist                                       []string
	MaxBytes, MaxDepth, MaxSteps, MaxCalls, MaxRows int
	MaxDuration                                     time.Duration
	MaxIntermediateBytes, MaxResultBytes            int
}

// DefaultReadPlanSettings returns the defaults with the feature disabled.
func DefaultReadPlanSettings() ReadPlanSettings {
	return ReadPlanSettings{
		MaxBytes: 16384, MaxDepth: 24, MaxSteps: 8, MaxCalls: 8, MaxRows: 100,
		MaxDuration: 2 * time.Second, MaxIntermediateBytes: 131072, MaxResultBytes: 32768,
	}
}

func (p ReadPlanSettings) usable() bool {
	if !p.Enabled || len(p.Allowlist) == 0 {
		return false
	}
	for _, name := range p.Allowlist {
		if !planToolName.MatchString(name) {
			return false
		}
	}
	return p.MaxBytes >= 1024 && p.MaxBytes <= 65536 && p.MaxDepth >= 8 && p.MaxDepth <= 64 &&
		p.MaxSteps >= 1 && p.MaxSteps <= 32 && p.MaxCalls >= 1 && p.MaxCalls <= 32 &&
		p.MaxRows >= 1 && p.MaxRows <= 1000 && p.MaxDuration >= time.Millisecond && p.MaxDuration <= 10*time.Second &&
		p.MaxIntermediateBytes >= 1024 && p.MaxIntermediateBytes <= 1048576 &&
		p.MaxResultBytes >= 1024 && p.MaxResultBytes <= 262144
}

func (s *Server) planTools(principal *Principal) map[string]string {
	p := s.Settings.ReadPlan
	names := map[string]string{}
	if !s.Settings.DataEnabled || !p.usable() {
		return names
	}
	for _, t := range s.dataTools() {
		if (t.action == "list" || t.action == "read") && slices.Contains(p.Allowlist, t.name) && principal.allowsTool(t.name) {
			_, table, _ := strings.Cut(t.name, "_")
			if schema, found := s.Records.Tables().Get(table); found {
				names[t.name] = schema.Tenant()
			}
		}
	}
	return names
}

func planDefinition(names map[string]string, settings ReadPlanSettings) tool {
	allowed := make([]string, 0, len(names))
	for name := range names {
		allowed = append(allowed, name)
	}
	slices.Sort(allowed)
	return tool{
		name: readPlanName, title: "Run a read plan", action: "plan", annotations: annotate("plan"),
		description: "Run a bounded plan of generated record reads with the current caller.",
		input: obj(map[string]any{
			"version": map[string]any{"type": "integer", "const": 1},
			"steps": map[string]any{"type": "array", "minItems": 1, "maxItems": min(settings.MaxSteps, settings.MaxCalls),
				"items": obj(map[string]any{"id": map[string]any{"type": "string"}, "tool": map[string]any{"enum": allowed},
					"arguments": map[string]any{"type": "object"}, "bindings": map[string]any{"type": "array",
						"description": "Bind a target to a path in an earlier step's data."}}, "id", "tool")},
			"output": obj(map[string]any{"step": map[string]any{"type": "string"},
				"op":   map[string]any{"enum": []string{"value", "project", "count", "group_count"}},
				"path": map[string]any{"type": "array"}, "field": map[string]any{"type": "string"},
				"fields": map[string]any{"type": "array"}}, "step", "op"),
		}, "version", "steps", "output"),
		output: obj(map[string]any{"version": map[string]any{"const": 1}, "value": map[string]any{},
			"complete": map[string]any{"type": "boolean"}, "incompleteSteps": map[string]any{"type": "array",
				"items": map[string]any{"type": "string"}}}, "version", "value", "complete", "incompleteSteps"),
	}
}

type readPlan struct {
	Version int        `json:"version"`
	Steps   []planStep `json:"steps"`
	Output  planOutput `json:"output"`
}

type planStep struct {
	ID           string          `json:"id"`
	Tool         string          `json:"tool"`
	Arguments    json.RawMessage `json:"arguments"`
	Bindings     json.RawMessage `json:"bindings"`
	args         map[string]any
	bindings     []planBinding
	tenantColumn string
}

type planBinding struct {
	Target []string `json:"target"`
	Step   string   `json:"step"`
	Path   []any    `json:"path"`
}

type planOutput struct {
	Step   string          `json:"step"`
	Op     string          `json:"op"`
	Path   json.RawMessage `json:"path"`
	Fields json.RawMessage `json:"fields"`
	Field  *string         `json:"field"`
	path   []any
	fields []string
}

func decodePlanType(raw []byte, dest any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	d.DisallowUnknownFields()
	return d.Decode(dest)
}

func planDepth(v any, depth int) bool {
	if depth <= 0 {
		return false
	}
	switch body := v.(type) {
	case map[string]any:
		for _, child := range body {
			if !planDepth(child, depth-1) {
				return false
			}
		}
	case []any:
		for _, child := range body {
			if !planDepth(child, depth-1) {
				return false
			}
		}
	}
	return true
}

func parseReadPlan(value map[string]any, settings ReadPlanSettings, eligible map[string]string) (*readPlan, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > settings.MaxBytes || !planDepth(value, settings.MaxDepth) {
		return nil, errInvalidPlan
	}
	var plan readPlan
	if decodePlanType(raw, &plan) != nil || plan.Version != 1 || len(plan.Steps) == 0 ||
		len(plan.Steps) > min(settings.MaxSteps, settings.MaxCalls) {
		return nil, errInvalidPlan
	}

	// encoding/json accepts case-insensitive struct keys. The wire contract is exact.
	if !planShape(value, []string{"version", "steps", "output"}) {
		return nil, errInvalidPlan
	}
	steps, _ := value["steps"].([]any)
	if len(steps) != len(plan.Steps) {
		return nil, errInvalidPlan
	}
	seen := map[string]bool{}
	for i := range plan.Steps {
		step := &plan.Steps[i]
		if !planShape(steps[i], []string{"id", "tool"}, "arguments", "bindings") {
			return nil, errInvalidPlan
		}
		tenant, allowed := eligible[step.Tool]
		if !planStepID.MatchString(step.ID) || seen[step.ID] || !allowed || !planToolName.MatchString(step.Tool) {
			return nil, errInvalidPlan
		}
		step.tenantColumn = tenant
		step.args = map[string]any{}
		if step.Arguments != nil && (decodePlanType(step.Arguments, &step.args) != nil || step.args == nil) {
			return nil, errInvalidPlan
		}
		if step.Bindings != nil {
			if decodePlanType(step.Bindings, &step.bindings) != nil || step.bindings == nil {
				return nil, errInvalidPlan
			}
			rawBindings, _ := steps[i].(map[string]any)["bindings"].([]any)
			if len(rawBindings) != len(step.bindings) {
				return nil, errInvalidPlan
			}
			for _, binding := range rawBindings {
				if !planShape(binding, []string{"target", "step", "path"}) {
					return nil, errInvalidPlan
				}
			}
		}
		list := strings.HasPrefix(step.Tool, "list_")
		if !validPlanArgs(step.args, list, tenant, false) {
			return nil, errInvalidPlan
		}
		targets := map[string]bool{}
		_, idSet := step.args["id"]
		for _, binding := range step.bindings {
			if !seen[binding.Step] || !validPlanPath(binding.Path) || !validPlanTarget(binding.Target, step.args, tenant, list) {
				return nil, errInvalidPlan
			}
			key := strings.Join(binding.Target, ".")
			if targets[key] || len(binding.Target) == 2 && targets[binding.Target[0]] {
				return nil, errInvalidPlan
			}
			if key == "queryParams" {
				for previous := range targets {
					if strings.HasPrefix(previous, "queryParams.") {
						return nil, errInvalidPlan
					}
				}
			}
			targets[key] = true
		}
		if !list && !idSet && !targets["id"] {
			return nil, errInvalidPlan
		}
		seen[step.ID] = true
	}

	if !seen[plan.Output.Step] || !plan.Output.validate(value["output"]) {
		return nil, errInvalidPlan
	}
	return &plan, nil
}

func planShape(value any, required []string, optional ...string) bool {
	o, ok := value.(map[string]any)
	if !ok {
		return false
	}
	for _, k := range required {
		if _, found := o[k]; !found {
			return false
		}
	}
	for k := range o {
		if !slices.Contains(required, k) && !slices.Contains(optional, k) {
			return false
		}
	}
	return true
}

func validPlanPath(path []any) bool {
	if path == nil {
		return false
	}
	for _, item := range path {
		switch item := item.(type) {
		case string:
		case json.Number:
			n, err := item.Int64()
			if err != nil || n < 0 || n > maxSafeInteger {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func validPlanTarget(target []string, args map[string]any, tenant string, list bool) bool {
	switch len(target) {
	case 1:
		_, exists := args[target[0]]
		return !exists && (target[0] == "queryParams" || target[0] == "id" && !list)
	case 2:
		q, _ := args["queryParams"].(map[string]any)
		_, exists := q[target[1]]
		return target[0] == "queryParams" && !exists && planQueryKey(target[1], tenant)
	default:
		return false
	}
}

func (out *planOutput) validate(original any) bool {
	required := []string{"op", "step"}
	switch out.Op {
	case "value":
		return planShape(original, required, "path") &&
			(out.Path == nil || decodePlanType(out.Path, &out.path) == nil && validPlanPath(out.path))
	case "count":
		return planShape(original, required)
	case "project":
		if !planShape(original, append(required, "fields")) || decodePlanType(out.Fields, &out.fields) != nil || len(out.fields) == 0 {
			return false
		}
		// A JSON null in a string slice would decode to the empty string.
		raw, _ := original.(map[string]any)["fields"].([]any)
		seen := map[string]bool{}
		for _, item := range raw {
			field, ok := item.(string)
			if !ok || seen[field] {
				return false
			}
			seen[field] = true
		}
		return len(raw) == len(out.fields)
	case "group_count":
		return planShape(original, append(required, "field")) && out.Field != nil
	}
	return false
}

func planQueryKey(k, tenant string) bool {
	if !planIdentifier.MatchString(k) || strings.EqualFold(k, tenant) {
		return false
	}
	switch strings.ToLower(k) {
	case "tenantid", "tenant_id", "with", "page", "per_page", "cursor", "cursor_column", "direction",
		"aggregate", "group_by", "explain", "total", "add_total", "skip_total", "lazy":
		return false
	default:
		return true
	}
}

func planLimit(v any) (int, bool) {
	var s string
	switch v := v.(type) {
	case json.Number:
		s = v.String()
	case string:
		s = v
	default:
		return 0, false
	}
	if s == "" || strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if errors.Is(err, strconv.ErrRange) {
		return maxSafeInteger, true
	}
	if err != nil || n == 0 {
		return 0, false
	}
	return int(min(n, uint64(maxSafeInteger))), true
}

func validPlanArgs(args map[string]any, list bool, tenant string, requireID bool) bool {
	if _, ok := args["id"]; !ok && requireID && !list {
		return false
	}
	for k, v := range args {
		switch k {
		case "id":
			if list {
				return false
			}
			switch id := v.(type) {
			case string:
				if id == "" {
					return false
				}
			case json.Number:
				n, err := id.Int64()
				if err != nil || n < -maxSafeInteger || n > maxSafeInteger {
					return false
				}
			default:
				return false
			}
		case "queryParams":
			q, ok := v.(map[string]any)
			if !ok {
				return false
			}
			for k, v := range q {
				if !planQueryKey(k, tenant) {
					return false
				}
				switch k {
				case "select":
					selection, ok := v.(string)
					if !ok || !planSelection.MatchString(selection) {
						return false
					}
				case "limit":
					if _, ok := planLimit(v); !list || !ok {
						return false
					}
				default:
					switch val := v.(type) {
					case string, bool:
					case json.Number:
						n, err := val.Float64()
						if err != nil || math.IsInf(n, 0) || math.Trunc(n) == n && math.Abs(n) > maxSafeInteger {
							return false
						}
					default:
						return false
					}
				}
			}
		default:
			return false
		}
	}
	return true
}

func planLookup(value any, path []any) (any, bool) {
	for _, item := range path {
		switch key := item.(type) {
		case string:
			o, ok := value.(map[string]any)
			if !ok {
				return nil, false
			}
			value, ok = o[key]
			if !ok {
				return nil, false
			}
		case json.Number:
			rows, ok := value.([]any)
			index, err := key.Int64()
			if !ok || err != nil || index < 0 || index >= int64(len(rows)) {
				return nil, false
			}
			value = rows[index]
		default:
			return nil, false
		}
	}
	return value, true
}

func (out planOutput) selectFrom(data any) (any, bool) {
	if out.Op == "value" {
		return planLookup(data, out.path)
	}
	rows, ok := data.([]any)
	if !ok {
		return nil, false
	}
	if out.Op == "count" {
		return len(rows), true
	}
	selected := make([]any, 0)
	groups := map[any]map[string]any{}
	for _, data := range rows {
		row, ok := data.(map[string]any)
		if !ok {
			return nil, false
		}
		if out.Op == "project" {
			fields := map[string]any{}
			for _, k := range out.fields {
				if v, ok := row[k]; ok {
					fields[k] = v
				}
			}
			selected = append(selected, fields)
			continue
		}
		key, present := row[*out.Field]
		_, stringKey := key.(string)
		if !present || key != nil && !stringKey {
			return nil, false
		}
		count, ok := groups[key]
		if !ok {
			count = map[string]any{"key": key, "count": 0}
			groups[key] = count
			selected = append(selected, count)
		}
		count["count"] = count["count"].(int) + 1
	}
	return selected, true
}

type planPage struct {
	data     any
	complete bool
}
type planRead func(context.Context, string, map[string]any, int) (planPage, string)

func (plan *readPlan) run(ctx context.Context, budget ReadPlanSettings, queryCap int, read planRead) *toolResult {
	ctx, cancel := context.WithTimeout(ctx, budget.MaxDuration)
	defer cancel()
	results := map[string]any{}
	incomplete := []string{}
	remaining, used := budget.MaxRows, 0
	for index, step := range plan.Steps {
		for _, binding := range step.bindings {
			v, found := planLookup(results[binding.Step], binding.Path)
			if !found {
				return planFailure("missing_reference", step.ID)
			}
			if len(binding.Target) == 1 {
				step.args[binding.Target[0]] = v
			} else {
				q, _ := step.args["queryParams"].(map[string]any)
				if q == nil {
					q = map[string]any{}
					step.args["queryParams"] = q
				}
				q[binding.Target[1]] = v
			}
		}
		list := strings.HasPrefix(step.Tool, "list_")
		if !validPlanArgs(step.args, list, step.tenantColumn, true) {
			return planFailure("invalid_arguments", step.ID)
		}
		cap := min(queryCap, remaining)
		if cap < 1 {
			return planFailure("budget_exceeded", step.ID)
		}
		if list {
			q, _ := step.args["queryParams"].(map[string]any)
			if q == nil {
				q = map[string]any{}
				step.args["queryParams"] = q
			}
			if n, ok := planLimit(q["limit"]); ok {
				cap = min(n, cap)
			}
			q["limit"] = json.Number(strconv.Itoa(cap))
		}
		if ctx.Err() != nil {
			return planFailure("deadline_exceeded", step.ID)
		}
		page, code := read(ctx, step.Tool, step.args, index)
		if ctx.Err() != nil {
			return planFailure("deadline_exceeded", step.ID)
		}
		if code != "" {
			return planFailure(code, step.ID)
		}
		encoded, err := json.Marshal(page.data)
		if err != nil {
			return planFailure("read_failed", step.ID)
		}
		used += len(encoded)
		var data any
		if decodePlanType(encoded, &data) != nil {
			return planFailure("read_failed", step.ID)
		}
		rows := 0
		if list {
			value, ok := data.([]any)
			if !ok {
				return planFailure("read_failed", step.ID)
			}
			rows = len(value)
		} else if data != nil {
			rows = 1
		}
		if rows > cap || used > budget.MaxIntermediateBytes {
			return planFailure("budget_exceeded", step.ID)
		}
		remaining -= rows
		results[step.ID] = data
		if !page.complete {
			incomplete = append(incomplete, step.ID)
		}
	}

	value, ok := plan.Output.selectFrom(results[plan.Output.Step])
	if !ok {
		return planFailure("invalid_output", "")
	}
	out := map[string]any{"version": 1, "value": value, "complete": len(incomplete) == 0, "incompleteSteps": incomplete}
	result := okResult(out, out)
	if data, err := json.Marshal(result.wire()); err != nil || len(data) > budget.MaxResultBytes {
		return planFailure("budget_exceeded", "")
	}
	if ctx.Err() != nil {
		return planFailure("deadline_exceeded", "")
	}
	return result
}

func planFailure(code, step string) *toolResult {
	var id any
	if step != "" {
		id = step
	}
	return errResult(compactJSON(map[string]any{"version": 1, "error": map[string]any{"code": code, "step": id}}))
}

func (s *Server) callReadPlan(ctx context.Context, c caller, args map[string]any) (*toolResult, error) {
	names := s.planTools(c.scopes)
	if len(names) == 0 {
		return nil, errNoTool
	}
	if !s.requireScope(c, false) {
		return nil, errForbidden
	}
	// The whole plan runs in one tenant, named beside the steps.
	ctx, c, args, terr := s.inTenant(ctx, c, args)
	if terr != nil {
		return nil, terr
	}
	budget := s.Settings.ReadPlan
	budget.MaxResultBytes = min(budget.MaxResultBytes, s.Settings.MaxResult)
	plan, err := parseReadPlan(args, budget, names)
	if err != nil {
		return nil, rpcErr(protocol.InvalidParams, "Invalid read plan")
	}
	return plan.run(ctx, budget, min(s.Settings.MaxPerPage, s.Records.ListLimit()), func(ctx context.Context, name string, args map[string]any, index int) (planPage, string) {
		if index > 0 && s.chargeMessages(ctx, 1, true) != nil {
			return planPage{}, "rate_limited"
		}
		reply, err := s.callRecordTool(ctx, c, name, args, true)
		if err != nil || reply.isError {
			return planPage{}, "read_failed"
		}
		envelope, ok := reply.text.(map[string]any)
		if !ok {
			return planPage{}, "read_failed"
		}
		data, found := envelope["data"]
		if !found {
			return planPage{}, "read_failed"
		}
		complete := true
		if strings.HasPrefix(name, "list_") {
			rows, ok := data.([]map[string]any)
			if !ok {
				return planPage{}, "read_failed"
			}
			q, _ := args["queryParams"].(map[string]any)
			cap, _ := planLimit(q["limit"])
			complete = len(rows) < cap
		}
		return planPage{data: data, complete: complete}, ""
	}), nil
}
