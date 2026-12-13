package handlers_test

import (
	"strconv"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
)

type aggBody struct {
	Data []map[string]any `json:"data"`
	Meta map[string]any   `json:"meta"`
}

// number reads a numeric answer the way a client would: SQLite hands numbers,
// PostgreSQL hands avg() and sum(numeric) as text, as PHP's PDO does.
func number(t *testing.T, v any) float64 {
	t.Helper()
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, err := strconv.ParseFloat(x, 64)
		if err != nil {
			t.Fatalf("not a number: %q", x)
		}
		return f
	}
	t.Fatalf("not a number: %#v", v)
	return 0
}

func orderFixture(t *testing.T) *laraveltest.Client {
	t.Helper()
	client := app(t)
	ctx := client.Context()
	for _, stmt := range []string{
		`insert into orders (number, status, customer_id, created_at, updated_at) values ('A', 'open', 1, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
		`insert into orders (number, status, customer_id, created_at, updated_at) values ('B', 'open', 2, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
		`insert into orders (number, status, customer_id, created_at, updated_at) values ('C', 'closed', 5, '2026-01-01 00:00:00', '2026-01-01 00:00:00')`,
	} {
		if _, err := db.From(ctx).Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	return client
}

// PHP QueryBuilderFiltersUtils::applyAggregateAndGroupBy (DynamicApiTest
// it_supports_group_by_and_aggregate): rows are the group columns plus
// `{func}_{column}` aliases, meta carries total, group_by and aggregate.
func TestAggregateGroupByCount(t *testing.T) {
	client := orderFixture(t)
	res := client.Get("/api/v1/orders?group_by=status&aggregate=count:id").AssertOK().
		AssertHeader("X-Total-Count", "2")
	body := res.JSON[aggBody]()
	got := map[string]float64{}
	for _, row := range body.Data {
		got[row["status"].(string)] = number(t, row["count_id"])
	}
	if got["open"] != 2 || got["closed"] != 1 || len(body.Data) != 2 {
		t.Fatalf("rows = %#v", body.Data)
	}
	if body.Meta["total"] != float64(2) {
		t.Errorf("meta.total = %v", body.Meta["total"])
	}
	if g, _ := body.Meta["group_by"].([]any); len(g) != 1 || g[0] != "status" {
		t.Errorf("meta.group_by = %#v", body.Meta["group_by"])
	}
	agg, _ := body.Meta["aggregate"].([]any)
	if len(agg) != 1 {
		t.Fatalf("meta.aggregate = %#v", body.Meta["aggregate"])
	}
	first := agg[0].(map[string]any)
	if first["function"] != "count" || first["column"] != "id" || first["alias"] != "count_id" {
		t.Errorf("meta.aggregate[0] = %#v", first)
	}
	if res.Header.Get("X-Cursor") != "" {
		t.Errorf("an aggregate answer carries no cursor")
	}
}

func TestAggregateWithoutColumnCountsRowsAndHasNoGroupBy(t *testing.T) {
	client := orderFixture(t)
	body := client.Get("/api/v1/orders?aggregate=count").AssertOK().JSON[aggBody]()
	if len(body.Data) != 1 || number(t, body.Data[0]["count"]) != 3 {
		t.Fatalf("rows = %#v", body.Data)
	}
	if _, has := body.Meta["group_by"]; has {
		t.Errorf("meta.group_by present without a group: %#v", body.Meta)
	}
	agg := body.Meta["aggregate"].([]any)[0].(map[string]any)
	if v, has := agg["column"]; !has || v != nil || agg["alias"] != "count" {
		t.Errorf("meta.aggregate[0] = %#v", agg)
	}
	if body.Meta["total"] != float64(1) {
		t.Errorf("meta.total = %v (rows of the answer, not records)", body.Meta["total"])
	}
}

func TestAggregateFunctionsOverANumericColumn(t *testing.T) {
	client := orderFixture(t)
	body := client.Get("/api/v1/orders?aggregate=sum:customer_id,avg:customer_id,min:customer_id,max:customer_id,count:customer_id").AssertOK().JSON[aggBody]()
	row := body.Data[0]
	want := map[string]float64{"sum_customer_id": 8, "avg_customer_id": 8.0 / 3, "min_customer_id": 1, "max_customer_id": 5, "count_customer_id": 3}
	for k, v := range want {
		if d := number(t, row[k]) - v; d > 1e-9 || d < -1e-9 {
			t.Errorf("%s = %v, want %v", k, row[k], v)
		}
	}
	if len(body.Meta["aggregate"].([]any)) != 5 {
		t.Errorf("meta.aggregate = %#v", body.Meta["aggregate"])
	}
}

// Filters narrow the rows first; sort, select, limit and pagination inputs do
// not apply to an aggregate answer (PHP clears orders and columns).
func TestAggregateUsesFiltersAndIgnoresSortSelectAndLimit(t *testing.T) {
	client := orderFixture(t)
	body := client.Get("/api/v1/orders?status=eq.open&aggregate=count&sortby=number&select=number&limit=1&per_page=1").AssertOK().JSON[aggBody]()
	if len(body.Data) != 1 || number(t, body.Data[0]["count"]) != 2 {
		t.Fatalf("rows = %#v", body.Data)
	}
	if _, has := body.Data[0]["number"]; has {
		t.Errorf("select leaked into an aggregate row: %#v", body.Data[0])
	}
}

// A hidden column is not groupable (PHP's allow-list drops it) and is an
// "Unknown column" 422 in an aggregate.
func TestAggregateHiddenColumn(t *testing.T) {
	client := app(t)
	body := client.Get("/api/v1/accounts?group_by=secret&aggregate=count").AssertOK().JSON[aggBody]()
	if _, has := body.Meta["group_by"]; has {
		t.Errorf("a hidden group_by column was accepted: %#v", body.Meta)
	}
	if len(body.Data) != 1 {
		t.Errorf("rows = %#v", body.Data)
	}
	client.Get("/api/v1/accounts?aggregate=sum:secret").AssertStatus(422)
}

// PHP falls back to the normal list when the aggregate parameter holds no
// usable token (`aggregate=,`).
func TestAggregateWithNoTokensFallsBackToTheList(t *testing.T) {
	client := orderFixture(t)
	body := client.Get("/api/v1/orders?aggregate=,").AssertOK().JSON[aggBody]()
	if len(body.Data) != 3 || body.Data[0]["number"] == nil {
		t.Fatalf("rows = %#v", body.Data)
	}
}

// A grouped timestamp column reads like any record column (applyCasts runs on
// the aggregate rows too).
func TestAggregateGroupByTimestampIsCast(t *testing.T) {
	client := orderFixture(t)
	body := client.Get("/api/v1/orders?group_by=created_at&aggregate=count").AssertOK().JSON[aggBody]()
	if len(body.Data) != 1 || body.Data[0]["created_at"] != "2026-01-01T00:00:00.000000Z" || number(t, body.Data[0]["count"]) != 3 {
		t.Fatalf("rows = %#v", body.Data)
	}
}

// PHP successWrapped leaves the `message` key out unless a caller passes one,
// and no controller does: a success envelope is success, error_code, data, meta.
func TestSuccessEnvelopeHasNoMessageLikePHP(t *testing.T) {
	client := orderFixture(t)
	for _, p := range []string{"/api/v1/orders", "/api/v1/orders/1", "/api/v1/orders?aggregate=count"} {
		body := client.Get(p).AssertOK().JSON[map[string]any]()
		if _, has := body["message"]; has {
			t.Errorf("%s: success envelope has a message: %#v", p, body)
		}
	}
}
