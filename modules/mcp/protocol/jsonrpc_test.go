package protocol_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/mcp/protocol"
)

func echo(_ context.Context, m protocol.Message) (any, error) {
	switch m.Method {
	case "ping":
		return map[string]any{}, nil
	case "boom":
		panic("secret path /etc/passwd")
	case "plain":
		return nil, errors.New("select * from users")
	case "rpc":
		return nil, protocol.Errorf(protocol.InvalidParams, "bad %s", "thing")
	}
	return map[string]any{"method": m.Method, "params": m.Params}, nil
}

func serve(t *testing.T, body string) (protocol.Outcome, string) {
	t.Helper()
	out := protocol.Dispatcher{Handle: echo, MaxBatch: 3, MaxBody: 1000}.Serve(context.Background(), []byte(body))
	raw, _ := json.Marshal(out.Body)
	return out, string(raw)
}

func TestSingleMessage(t *testing.T) {
	out, raw := serve(t, `{"jsonrpc":"2.0","id":"abc","method":"ping"}`)
	if out.Status != 200 || raw != `{"jsonrpc":"2.0","id":"abc","result":{}}` {
		t.Fatalf("%d %s", out.Status, raw)
	}
	_, raw = serve(t, `{"jsonrpc":"2.0","id":12345678901234567890,"method":"x","params":{"n":9007199254740993}}`)
	if !strings.Contains(raw, `"id":12345678901234567890`) || !strings.Contains(raw, `"n":9007199254740993`) {
		t.Fatalf("numbers lost precision: %s", raw)
	}
}

func TestParseAndStructureErrors(t *testing.T) {
	for body, want := range map[string]struct {
		status int
		code   int
	}{
		`{nope`: {400, protocol.ParseError},
		`{"jsonrpc":"2.0","id":1,"method":"x"} junk`: {400, protocol.ParseError},
		`[]`:                      {200, protocol.InvalidRequest},
		`[1,2,3,4]`:               {200, protocol.InvalidRequest},
		strings.Repeat("a", 1001): {413, protocol.InvalidRequest},
	} {
		out, raw := serve(t, body)
		if out.Status != want.status || !strings.Contains(raw, `"code":`+itoa(want.code)) || !strings.Contains(raw, `"id":null`) {
			t.Errorf("%.20q: %d %s", body, out.Status, raw)
		}
	}
	for _, body := range []string{
		`"x"`, `7`, `{"jsonrpc":"1.0","id":1,"method":"x"}`, `{"id":1,"method":"x"}`,
		`{"jsonrpc":"2.0","id":true,"method":"x"}`, `{"jsonrpc":"2.0","id":{},"method":"x"}`,
		`{"jsonrpc":"2.0","id":1}`, `{"jsonrpc":"2.0","id":1,"method":""}`, `{"jsonrpc":"2.0","id":1,"method":5}`,
		`{"jsonrpc":"2.0","id":"` + strings.Repeat("i", 257) + `","method":"x"}`,
		`{"jsonrpc":"2.0","id":1,"method":"` + strings.Repeat("m", 129) + `"}`,
	} {
		out, raw := serve(t, body)
		if out.Status != 200 || !strings.Contains(raw, `"code":-32600`) {
			t.Errorf("%.40q: %d %s", body, out.Status, raw)
		}
	}
	_, raw := serve(t, `{"jsonrpc":"2.0","id":3,"method":"x","params":[1]}`)
	if !strings.Contains(raw, `"code":-32602`) || !strings.Contains(raw, `"id":3`) {
		t.Errorf("%s", raw)
	}
}

func TestBatchOrderNotificationsAndNoContent(t *testing.T) {
	out, raw := serve(t, `[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"ping"},{"jsonrpc":"2.0","id":2,"method":"rpc"}]`)
	if out.Status != 200 || !strings.HasPrefix(raw, `[{"jsonrpc":"2.0","id":1,`) || !strings.Contains(raw, `"id":2,"error":{"code":-32602,"message":"bad thing"}`) {
		t.Fatalf("%d %s", out.Status, raw)
	}
	out, _ = serve(t, `{"jsonrpc":"2.0","method":"ping"}`)
	if out.Status != 204 || out.Body != nil {
		t.Fatalf("notification: %+v", out)
	}
	// tools/call as a notification never runs.
	ran := false
	d := protocol.Dispatcher{Handle: func(context.Context, protocol.Message) (any, error) { ran = true; return nil, nil }}
	if out := d.Serve(context.Background(), []byte(`{"jsonrpc":"2.0","method":"tools/call","params":{}}`)); out.Status != 204 || ran {
		t.Fatalf("ran=%v %+v", ran, out)
	}
}

func TestHandlerFailuresNeverLeakTheirText(t *testing.T) {
	for _, method := range []string{"boom", "plain"} {
		out, raw := serve(t, `{"jsonrpc":"2.0","id":1,"method":"`+method+`"}`)
		if out.Status != 200 || !strings.Contains(raw, `"code":-32603`) || strings.Contains(raw, "select") || strings.Contains(raw, "passwd") {
			t.Errorf("%s: %s", method, raw)
		}
	}
}

func TestBeforeHookCanRefuseTheWholeBody(t *testing.T) {
	var seen int
	d := protocol.Dispatcher{Handle: echo, MaxBatch: 5, Before: func(_ context.Context, n int) *protocol.Outcome {
		seen = n
		o := protocol.Quick(429, protocol.ServerError, "Rate limit exceeded. Try again later.")
		o.RetryAfter = 5
		return &o
	}}
	out := d.Serve(context.Background(), []byte(`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","id":2,"method":"ping"}]`))
	if seen != 2 || out.Status != 429 || out.RetryAfter != 5 {
		t.Fatalf("seen=%d %+v", seen, out)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }
