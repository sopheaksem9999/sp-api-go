package commands_test

import (
	"go/format"
	"go/parser"
	"go/token"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
)

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// assertGoFile checks the file parses and is gofmt-clean.
func assertGoFile(t *testing.T, path string) {
	t.Helper()
	src := readFile(t, path)
	if _, err := parser.ParseFile(token.NewFileSet(), path, src, parser.AllErrors); err != nil {
		t.Fatalf("%s does not parse: %v\n%s", path, err, src)
	}
	formatted, err := format.Source([]byte(src))
	if err != nil || string(formatted) != src {
		t.Errorf("%s is not gofmt-clean (%v):\n%s", path, err, src)
	}
}

func TestMakeTableWritesAStubAndRegisterAll(t *testing.T) {
	c := newApp(t, nil)
	dir := filepath.Join(t.TempDir(), "tables")

	r := c.Command("sp-api:make-table order_items --dir " + dir + " --tenant --soft-deletes --table order_lines").AssertSuccessful()
	if !strings.Contains(r.Stdout, "order_items_table.go") {
		t.Errorf("the output must name the file: %s", r.Stdout)
	}
	file := filepath.Join(dir, "order_items_table.go")
	assertGoFile(t, file)
	src := readFile(t, file)
	for _, want := range []string{"package tables", "func RegisterOrderItems(r *spapi.Registry)", `schema.NewTable("order_lines")`, `PmsName("order_items")`, `TenantColumn("tenant_id")`, "SoftDeletes(true)"} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	all := filepath.Join(dir, "register_all.go")
	assertGoFile(t, all)
	if s := readFile(t, all); !strings.Contains(s, "Code generated") || !strings.Contains(s, "DO NOT EDIT.") || !strings.Contains(s, "RegisterOrderItems(r)") {
		t.Errorf("register_all.go: %s", s)
	}

	// It never overwrites without --force.
	before := readFile(t, file)
	r = c.Command("sp-api:make-table order_items --dir " + dir)
	if r.Code != 1 || !strings.Contains(r.Stderr, "--force") {
		t.Errorf("overwrite must fail with a hint: %d %s", r.Code, r.Stderr)
	}
	if readFile(t, file) != before {
		t.Error("the file changed without --force")
	}
	c.Command("sp-api:make-table order_items --dir " + dir + " --force").AssertSuccessful()
	if readFile(t, file) == before {
		t.Error("--force did not rewrite the file (the options differ)")
	}

	// A second table is added to RegisterAll, sorted.
	c.Command("sp-api:make-table accounts_x --dir " + dir).AssertSuccessful()
	s := readFile(t, all)
	if a, b := strings.Index(s, "RegisterAccountsX(r)"), strings.Index(s, "RegisterOrderItems(r)"); a < 0 || b < 0 || a > b {
		t.Errorf("RegisterAll must list both, sorted:\n%s", s)
	}
}

func TestMakeTableAliasesAndOptOut(t *testing.T) {
	c := newApp(t, nil)
	dir := filepath.Join(t.TempDir(), "tables")
	for i, name := range []string{"sp-api:record", "sp-api:make-record-table", "sp-laravel-api:record", "sp-laravel-api:make-record-table"} {
		c.Command(name + " t" + string(rune('a'+i)) + " --no-register-all --dir " + dir).AssertSuccessful()
	}
	if _, err := os.Stat(filepath.Join(dir, "register_all.go")); err == nil {
		t.Error("--no-register-all still wrote register_all.go")
	}
	if _, err := os.Stat(filepath.Join(dir, "td_table.go")); err != nil {
		t.Error(err)
	}
}

func TestMakeTableRefusesBadNames(t *testing.T) {
	c := newApp(t, nil)
	dir := filepath.Join(t.TempDir(), "tables")
	for _, name := range []string{"../evil", "a-b", "1abc", "a.b", "a/b", "a b", `""`} {
		r := c.CommandArgs([]string{"sp-api:make-table", strings.Trim(name, `"`), "--dir", dir})
		if r.Code == 0 {
			t.Errorf("%q must be refused", name)
		}
	}
	if r := c.Command("sp-api:make-table ok --table bad-name --dir " + dir); r.Code == 0 {
		t.Error("a bad --table must be refused")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Errorf("a refused name must write nothing: %v", entries)
	}
}

func TestMakeTableKeepsAHandWrittenRegisterAll(t *testing.T) {
	c := newApp(t, nil)
	dir := t.TempDir()
	hand := "package tables\n\nfunc RegisterAll() {}\n"
	if err := os.WriteFile(filepath.Join(dir, "register_all.go"), []byte(hand), 0o644); err != nil {
		t.Fatal(err)
	}
	r := c.Command("sp-api:make-table things --dir " + dir).AssertSuccessful()
	if got := readFile(t, filepath.Join(dir, "register_all.go")); got != hand {
		t.Errorf("a register_all.go without the generated header must be left alone, got:\n%s", got)
	}
	if !strings.Contains(r.Stdout+r.Stderr, "register_all.go") {
		t.Errorf("it must say why register_all.go was skipped: %s", r.Stdout+r.Stderr)
	}
}

func createGadgets(t *testing.T, c *laraveltest.Client) {
	t.Helper()
	id := "integer primary key autoincrement"
	if db.From(c.Context()).Dialect() == db.Postgres {
		id = "bigserial primary key"
	}
	exec(t, c, `create table gadgets (id `+id+`, name varchar(255) not null, price numeric(10,2), deleted_at timestamp, created_at timestamp, updated_at timestamp, password varchar(255))`)
	exec(t, c, `create table gizmo_parts (id `+id+`, label varchar(100) not null, gadget_id bigint)`)
}

func TestGenerateTablesDirWritesOneFilePerTable(t *testing.T) {
	c := newApp(t, nil)
	createGadgets(t, c)
	dir := filepath.Join(t.TempDir(), "tables")

	r := c.Command("sp-api:generate-tables --dir " + dir).AssertSuccessful()
	if strings.Contains(r.Stdout, "schema.NewTable") {
		t.Error("--dir must not print the source")
	}
	gadgets := filepath.Join(dir, "gadgets_table.go")
	parts := filepath.Join(dir, "gizmo_parts_table.go")
	for _, f := range []string{gadgets, parts, filepath.Join(dir, "register_all.go")} {
		assertGoFile(t, f)
	}
	src := readFile(t, gadgets)
	for _, want := range []string{"func RegisterGadgets(r *spapi.Registry)", `schema.NewTable("gadgets")`, `Hidden("password")`, "SoftDeletes(true)", "r.RegisterTable("} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in:\n%s", want, src)
		}
	}
	if !strings.Contains(readFile(t, parts), "func RegisterGizmoParts(") {
		t.Error("RegisterGizmoParts missing")
	}
	all := readFile(t, filepath.Join(dir, "register_all.go"))
	if a, b := strings.Index(all, "RegisterGadgets(r)"), strings.Index(all, "RegisterGizmoParts(r)"); a < 0 || b < 0 || a > b {
		t.Errorf("RegisterAll must call both, sorted:\n%s", all)
	}
	// Tables the app already registers are not generated.
	if _, err := os.Stat(filepath.Join(dir, "accounts_table.go")); err == nil {
		t.Error("a registered table was generated")
	}

	// A second run skips what exists and is idempotent.
	if err := os.WriteFile(gadgets, []byte(src+"// mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r = c.Command("sp-api:generate-tables --dir " + dir).AssertSuccessful()
	if !strings.Contains(readFile(t, gadgets), "// mine") {
		t.Error("an existing file was overwritten without --force")
	}
	if !strings.Contains(r.Stdout+r.Stderr, "gadgets_table.go") {
		t.Errorf("skipped files must be reported: %s", r.Stdout+r.Stderr)
	}
	c.Command("sp-api:generate-tables --force --dir " + dir).AssertSuccessful()
	if strings.Contains(readFile(t, gadgets), "// mine") {
		t.Error("--force did not overwrite")
	}
	// --table narrows, --no-register-all opts out.
	dir2 := filepath.Join(t.TempDir(), "narrow")
	c.Command("sp-api:generate-tables --table gadgets --no-register-all --dir " + dir2).AssertSuccessful()
	if _, err := os.Stat(filepath.Join(dir2, "gizmo_parts_table.go")); err == nil {
		t.Error("--table did not narrow")
	}
	if _, err := os.Stat(filepath.Join(dir2, "register_all.go")); err == nil {
		t.Error("--no-register-all still wrote register_all.go")
	}
}

func TestGenerateTablesDirConflictsWithOutput(t *testing.T) {
	c := newApp(t, nil)
	c.Command("sp-api:generate-tables --dir " + t.TempDir() + " --output x.go").AssertExitCode(1)
}

// The generated package must compile: vet it inside this module (a throwaway
// directory the go tool ignores in ./... patterns) and run gofmt on it.
func TestGeneratedTablesCompile(t *testing.T) {
	goBin, err := osexec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on PATH")
	}
	c := newApp(t, nil)
	createGadgets(t, c)
	dir, err := os.MkdirTemp("../internal", "_gen")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	c.Command("sp-api:generate-tables --dir " + dir).AssertSuccessful()
	c.Command("sp-api:make-table stub_rows --dir " + dir + " --tenant --soft-deletes").AssertSuccessful()

	vet := osexec.Command(goBin, "vet", "./"+filepath.ToSlash(filepath.Join("internal", filepath.Base(dir))))
	vet.Dir = ".."
	if out, err := vet.CombinedOutput(); err != nil {
		t.Fatalf("go vet on the generated package: %v\n%s", err, out)
	}
	fmtOut, err := osexec.Command("gofmt", "-l", dir).CombinedOutput()
	if err != nil || len(strings.TrimSpace(string(fmtOut))) > 0 {
		t.Errorf("gofmt -l: %v %s", err, fmtOut)
	}
}

func TestSetupPrintsTheFolderLayoutAndScaffoldCommands(t *testing.T) {
	c := newApp(t, nil)
	r := c.Command("sp-api:setup").AssertSuccessful()
	for _, want := range []string{"tables/", "register_all.go", "sp-api:make-table", "sp-api:generate-tables --dir", "RegisterAll"} {
		if !strings.Contains(r.Stdout, want) {
			t.Errorf("setup output lacks %q:\n%s", want, r.Stdout)
		}
	}
}
