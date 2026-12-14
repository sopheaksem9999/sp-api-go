package mcp

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestReadPlanSharedVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/mcp-read-plan-v1-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Allowlist []string `json:"allowlist"`
		Vectors   []struct {
			Name  string         `json:"name"`
			Plan  map[string]any `json:"plan"`
			Calls []struct {
				Tool      string         `json:"tool"`
				Arguments map[string]any `json:"arguments"`
				Data      any            `json:"data"`
				Complete  bool           `json:"complete"`
				Failure   string         `json:"failure"`
			} `json:"calls"`
			Error    map[string]any `json:"error"`
			Result   any            `json:"result"`
			RPCError int            `json:"rpcError"`
		} `json:"vectors"`
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.UseNumber()
	if err := d.Decode(&fixture); err != nil {
		t.Fatal(err)
	}

	settings := DefaultReadPlanSettings()
	eligible := map[string]string{}
	for _, name := range fixture.Allowlist {
		eligible[name] = "tenant_id"
	}
	for _, vector := range fixture.Vectors {
		t.Run(vector.Name, func(t *testing.T) {
			plan, err := parseReadPlan(vector.Plan, settings, eligible)
			if vector.RPCError != 0 {
				if err == nil {
					t.Fatal("expected preflight rejection")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			result := plan.run(context.Background(), settings, 100, func(_ context.Context, tool string, args map[string]any, index int) (planPage, string) {
				if index >= len(vector.Calls) {
					t.Fatal("unexpected read")
				}
				call := vector.Calls[index]
				if strings.HasPrefix(tool, "list_") {
					q := args["queryParams"].(map[string]any)
					if q["limit"] != json.Number(strconv.Itoa(100-index)) {
						t.Fatalf("want remaining row cap, got %v", q)
					}
					delete(q, "limit")
					if len(q) == 0 && call.Arguments["queryParams"] == nil {
						delete(args, "queryParams")
					}
				}
				if tool != call.Tool || compactJSON(args) != compactJSON(call.Arguments) {
					t.Fatalf("read %s %v; want %s %v", tool, args, call.Tool, call.Arguments)
				}
				return planPage{data: call.Data, complete: call.Complete}, call.Failure
			})
			if vector.Error != nil {
				want := compactJSON(map[string]any{"version": 1, "error": vector.Error})
				if !result.isError || result.message != want {
					t.Fatalf("got %#v, want %s", result, want)
				}
				return
			}
			if result.isError || compactJSON(result.structured) != compactJSON(vector.Result) {
				t.Fatalf("got %s, want %s", compactJSON(result.wire()), compactJSON(vector.Result))
			}
		})
	}
}

func TestReadPlanStopsAfterQueryContextExpires(t *testing.T) {
	settings := DefaultReadPlanSettings()
	settings.MaxDuration = time.Millisecond
	var args map[string]any
	if err := decodePlanType([]byte(`{"version":1,"steps":[{"id":"one","tool":"list_orders"},{"id":"two","tool":"list_orders"}],"output":{"step":"two","op":"count"}}`), &args); err != nil {
		t.Fatal(err)
	}
	plan, err := parseReadPlan(args, settings, map[string]string{"list_orders": ""})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	result := plan.run(context.Background(), settings, 100, func(ctx context.Context, _ string, _ map[string]any, _ int) (planPage, string) {
		calls++
		<-ctx.Done()
		return planPage{}, "read_failed"
	})
	if !result.isError || !strings.Contains(result.message, `"code":"deadline_exceeded"`) || calls != 1 {
		t.Fatalf("got %#v after %d reads", result, calls)
	}
}
