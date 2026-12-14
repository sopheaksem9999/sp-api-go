package access_test

import (
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/access"
)

func ptr(s string) *string { return &s }

func TestTenantStatementIsASetConfigBindWithTransactionScope(t *testing.T) {
	sql, args := access.TenantStatement(ptr("42"))
	if sql != "select set_config('app.tenant_id', ?, true)" {
		t.Fatalf("sql = %q", sql)
	}
	if len(args) != 1 || args[0] != "42" {
		t.Fatalf("args = %v", args)
	}
}

func TestTenantStatementWithoutATenantResetsToEmptyString(t *testing.T) {
	for _, in := range []*string{nil, ptr(""), ptr("   ")} {
		sql, args := access.TenantStatement(in)
		if sql != "select set_config('app.tenant_id', ?, true)" || len(args) != 1 || args[0] != "" {
			t.Fatalf("TenantStatement(%v) = %q %v, want an empty-string bind", in, sql, args)
		}
	}
}

func TestEnableRLSStatementsMatchThePHPCommand(t *testing.T) {
	got, err := access.EnableRLSStatements("notes", "tenant_id", "uuid")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"ALTER TABLE notes ENABLE ROW LEVEL SECURITY;",
		"DROP POLICY IF EXISTS tenant_isolation ON notes;",
		"CREATE POLICY tenant_isolation ON notes" +
			" USING (NULLIF(current_setting('app.tenant_id', true), '') IS NULL" +
			" OR tenant_id = NULLIF(current_setting('app.tenant_id', true), '')::uuid);",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d statements: %v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statement %d:\n got %s\nwant %s", i, got[i], want[i])
		}
	}
	for _, s := range got {
		if strings.Contains(strings.ToUpper(s), "FORCE ROW LEVEL SECURITY") {
			t.Fatalf("RLS is defence in depth, FORCE must not be assumed: %s", s)
		}
	}
}

func TestEnableRLSStatementsRefuseUnsafeInput(t *testing.T) {
	cases := []struct{ table, column, cast string }{
		{"notes; drop table x", "tenant_id", "uuid"},
		{"notes", "tenant_id or 1=1", "uuid"},
		{"notes", "tenant_id", "jsonb"},
		{"", "tenant_id", "uuid"},
		{"notes", "", "uuid"},
	}
	for _, c := range cases {
		if _, err := access.EnableRLSStatements(c.table, c.column, c.cast); err == nil {
			t.Fatalf("%+v was accepted", c)
		}
	}
	// A schema-qualified table is fine; the cast is limited to what PHP offers.
	if _, err := access.EnableRLSStatements("app.notes", "tenant_id", "bigint"); err != nil {
		t.Fatal(err)
	}
	if _, err := access.EnableRLSStatements("notes", "tenant_id", "text"); err != nil {
		t.Fatal(err)
	}
}

func TestRLSCastFor(t *testing.T) {
	for in, want := range map[string]string{"integer": "bigint", "bigint": "bigint", "uuid": "uuid", "string": "text", "": "text"} {
		if got := access.RLSCastFor(in); got != want {
			t.Fatalf("RLSCastFor(%q) = %q, want %q", in, got, want)
		}
	}
}
