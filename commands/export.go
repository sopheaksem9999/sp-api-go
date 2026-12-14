package commands

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.laravel.com/console"

	"github.com/sopheaksem9999/sp-api-go/modules/exporters"
)

// document is the part of the OpenAPI document the exporters' summaries read.
type document struct {
	Paths map[string]map[string]json.RawMessage `json:"paths"`
}

func (d document) tags() []string {
	seen := map[string]bool{}
	var out []string
	for _, methods := range d.Paths {
		for _, raw := range methods {
			var op struct {
				Tags []string `json:"tags"`
			}
			if json.Unmarshal(raw, &op) != nil {
				continue
			}
			for _, tag := range op.Tags {
				if k := strings.ToLower(tag); !seen[k] {
					seen[k] = true
					out = append(out, k)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// exportOpenAPI (PHP `export-openapi`).
type exportOpenAPI struct {
	env            *Env
	output, format string
	pretty         bool
}

func (*exportOpenAPI) Name() string      { return "sp-api:export-openapi" }
func (*exportOpenAPI) Aliases() []string { return []string{"sp-laravel-api:export-openapi"} }
func (*exportOpenAPI) Description() string {
	return "Export the OpenAPI 3.0.3 specification generated from the registered tables"
}
func (e *exportOpenAPI) Flags(f *flag.FlagSet) {
	f.StringVar(&e.output, "output", "", "Output file path (relative to the working directory). Defaults to openapi-schema.json")
	f.StringVar(&e.format, "format", "json", "Output format: json or yaml")
	f.BoolVar(&e.pretty, "pretty", false, "Pretty-print JSON output (ignored for YAML)")
}

func (e *exportOpenAPI) Run(_ context.Context, c *console.Console) error {
	spec, err := e.env.Spec()
	if err != nil {
		return fail(c, 1, "Failed to generate OpenAPI specification.")
	}
	format := strings.ToLower(strings.TrimSpace(e.format))
	if format == "" {
		format = "json"
	}
	if !slices.Contains([]string{"json", "yaml", "yml"}, format) {
		return fail(c, 1, "Invalid format %q. Supported values: json, yaml", e.format)
	}
	path := e.output
	if path == "" {
		path = e.env.OpenAPIOutput
	}
	if path == "" {
		path = "openapi-schema.json"
	}
	// The extension follows the format.
	yaml := format != "json"
	switch ext := strings.ToLower(filepath.Ext(path)); {
	case yaml && ext == ".json":
		path = strings.TrimSuffix(path, filepath.Ext(path)) + ".yaml"
	case !yaml && (ext == ".yaml" || ext == ".yml"):
		path = strings.TrimSuffix(path, filepath.Ext(path)) + ".json"
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fail(c, 1, "Failed to create directory: %s", filepath.Dir(path))
	}
	var content []byte
	if yaml {
		content, err = toYAML(spec)
	} else {
		content, err = renderJSON(spec, e.pretty)
	}
	if err != nil {
		return fail(c, 1, "Failed to render specification.")
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return fail(c, 1, "Failed to write file: %s", path)
	}
	var doc struct {
		OpenAPI string `json:"openapi"`
		document
	}
	_ = json.Unmarshal(spec, &doc)
	c.Info("OpenAPI specification exported successfully.")
	c.Line("  Output : " + path)
	c.Line("  Format : " + strings.ToUpper(strings.Replace(format, "yml", "yaml", 1)))
	c.Linef("  Paths  : %d path(s)", len(doc.Paths))
	c.Line("  Version: " + orDefault(doc.OpenAPI, "n/a"))
	return nil
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// renderJSON re-encodes the document without HTML escaping (PHP
// JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE), indented with four spaces
// when pretty.
func renderJSON(spec []byte, pretty bool) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if pretty {
		enc.SetIndent("", "    ")
	}
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// exportCmd is what the Bruno and Postman commands share (PHP
// AbstractExportCommand).
type exportCmd struct {
	env                   *Env
	format, defaultOutput string
	output, regen         string
	force, dryRun         bool
}

func (x *exportCmd) flags(f *flag.FlagSet) {
	f.StringVar(&x.output, "output", "", "Output path (relative to the working directory). Defaults to "+x.defaultOutput)
	f.StringVar(&x.regen, "regen", "", `Comma-separated table keys to regenerate, or "all". Tables not listed are skipped if already in the collection`)
	f.BoolVar(&x.force, "force", false, "Regenerate all package-generated requests and collection support files")
	f.BoolVar(&x.dryRun, "dry-run", false, "Print the diff summary; do not write files")
}

// prepare reads the document, validates the options and returns the export
// options. A non-nil error has already been reported.
func (x *exportCmd) prepare(c *console.Console) (spec []byte, doc document, opts exporters.Options, err error) {
	opts = x.env.Export
	var regen []string
	for _, k := range strings.Split(x.regen, ",") {
		if k = strings.TrimSpace(k); k != "" {
			regen = append(regen, k)
		}
	}
	if x.force && len(regen) > 0 {
		return nil, doc, opts, fail(c, 2, "The --force and --regen options cannot be used together.")
	}
	if x.force {
		regen = []string{"all"}
	}
	if spec, err = x.env.Spec(); err != nil {
		return nil, doc, opts, fail(c, 1, "Failed to generate OpenAPI specification.")
	}
	_ = json.Unmarshal(spec, &doc)
	if len(regen) > 0 && !slices.Contains(regen, "all") {
		available := doc.tags()
		var invalid []string
		for _, k := range regen {
			if !slices.Contains(available, strings.ToLower(k)) {
				invalid = append(invalid, k)
			}
		}
		if len(invalid) > 0 {
			c.Error("Invalid --regen value(s): " + strings.Join(invalid, ", "))
			c.Line("Available tables: " + strings.Join(available, ", "))
			return nil, doc, opts, console.Exit(2)
		}
	}
	opts.Regen, opts.Force = regen, x.force
	return spec, doc, opts, nil
}

func (x *exportCmd) summary(c *console.Console, doc document, path string, r *exporters.Result) {
	c.Linef("OpenAPI spec loaded: %d paths, %d tags", len(doc.Paths), len(doc.tags()))
	c.Line("Collection: " + path)
	c.NewLine()
	c.Linef("+ Added       (%d)  %s", len(r.Added), strings.Join(r.Added, ", "))
	c.Linef("~ Regenerated (%d)  %s", len(r.Regenerated), strings.Join(r.Regenerated, ", "))
	c.Linef("- Skipped     (%d)  %s", len(r.Skipped), strings.Join(r.Skipped, ", "))
	c.Linef("? Suggestions (%d)  %s", len(r.Suggestions), strings.Join(r.Suggestions, ", "))
}

func (x *exportCmd) path() string {
	if x.output != "" {
		return x.output
	}
	return x.defaultOutput
}

type exportBruno struct{ exportCmd }

func (*exportBruno) Name() string      { return "sp-api:export-bruno" }
func (*exportBruno) Aliases() []string { return []string{"sp-laravel-api:export-bruno"} }
func (*exportBruno) Description() string {
	return "Export the OpenAPI spec to a Bruno collection folder with sub-folders for each table"
}
func (x *exportBruno) Flags(f *flag.FlagSet) { x.flags(f) }

func (x *exportBruno) Run(_ context.Context, c *console.Console) error {
	spec, doc, opts, err := x.prepare(c)
	if err != nil {
		return err
	}
	dir := x.path()
	var existing map[string]string
	if info, statErr := os.Stat(dir); statErr == nil && info.IsDir() {
		existing = map[string]string{}
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, _ error) error {
			if d == nil || d.IsDir() || (filepath.Ext(p) != ".bru" && d.Name() != "bruno.json") {
				return nil
			}
			if raw, readErr := os.ReadFile(p); readErr == nil {
				rel, _ := filepath.Rel(dir, p)
				existing[filepath.ToSlash(rel)] = string(raw)
			}
			return nil
		})
		if len(existing) == 0 {
			existing = nil
		}
	}
	files, result, err := exporters.ExportBruno(spec, existing, opts)
	if err != nil {
		return fail(c, 1, "Failed to render Bruno collection.")
	}
	x.summary(c, doc, dir, result)
	if x.dryRun {
		return nil
	}
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return fail(c, 1, "Failed to create directory: %s", filepath.Dir(full))
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			return fail(c, 1, "Failed to write file: %s", full)
		}
	}
	c.NewLine()
	c.Line("Done. Run with --regen=all to regenerate the full collection.")
	return nil
}

type exportPostman struct{ exportCmd }

func (*exportPostman) Name() string      { return "sp-api:export-postman" }
func (*exportPostman) Aliases() []string { return []string{"sp-laravel-api:export-postman"} }
func (*exportPostman) Description() string {
	return "Export the OpenAPI spec to a Postman v2.1 collection file"
}
func (x *exportPostman) Flags(f *flag.FlagSet) { x.flags(f) }

func (x *exportPostman) Run(_ context.Context, c *console.Console) error {
	spec, doc, opts, err := x.prepare(c)
	if err != nil {
		return err
	}
	path := x.path()
	var existing map[string]any
	if raw, readErr := os.ReadFile(path); readErr == nil && len(bytes.TrimSpace(raw)) > 0 {
		if json.Unmarshal(raw, &existing) != nil || existing == nil {
			return fail(c, 1, "Existing file at %s is not valid JSON.", path)
		}
	}
	collection, result, err := exporters.ExportPostman(spec, existing, opts)
	if err != nil {
		return fail(c, 1, "Failed to render Postman collection.")
	}
	x.summary(c, doc, path, result)
	if x.dryRun {
		return nil
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "    ")
	if err := enc.Encode(collection); err != nil {
		return fail(c, 1, "Failed to encode collection.")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fail(c, 1, "Failed to create directory: %s", filepath.Dir(path))
	}
	if err := os.WriteFile(path, bytes.TrimRight(buf.Bytes(), "\n"), 0o644); err != nil {
		return fail(c, 1, "Failed to write file: %s", path)
	}
	c.NewLine()
	c.Line("Done. Run with --regen=all to regenerate the full collection.")
	return nil
}

// --- YAML -------------------------------------------------------------------

// toYAML renders a JSON document as YAML the way PHP's export-openapi does:
// two-space indent, lists as `- `, multi-line strings as block scalars, and
// strings that a YAML parser could misread quoted. Keys are sorted below the
// top level (PHP keeps insertion order; Go decodes to maps).
func toYAML(spec []byte) ([]byte, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	return []byte(strings.Join(yamlLines(v, 0), "\n")), nil
}

var (
	keySpecial    = regexp.MustCompile(`[:#\[\]{},&*?|\-<>=!%@` + "`" + `'"]`)
	scalarSpecial = regexp.MustCompile(`(?i)^[\s\-?:#\[\]{},&*!|>'"%@` + "`" + `]|[\s:]$|^(true|false|null|~|\d.*)$`)
)

func yamlKey(k string) string {
	if keySpecial.MatchString(k) || strings.TrimSpace(k) != k {
		return `"` + addSlashes(k) + `"`
	}
	return k
}

func addSlashes(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

func yamlScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case bool:
		return fmt.Sprint(x)
	case json.Number:
		return x.String()
	case string:
		if strings.Contains(x, "\n") {
			return "|\n  " + strings.ReplaceAll(x, "\n", "\n  ")
		}
		if scalarSpecial.MatchString(x) {
			return `"` + addSlashes(x) + `"`
		}
		return x
	}
	return fmt.Sprint(v)
}

func yamlLines(v any, indent int) []string {
	pad := strings.Repeat("  ", indent)
	var lines []string
	emit := func(key string, value any) {
		prefix := ""
		if key != "" {
			prefix = yamlKey(key) + ": "
		}
		switch x := value.(type) {
		case map[string]any:
			if len(x) == 0 {
				lines = append(lines, pad+prefix+"[]")
				return
			}
			if prefix != "" {
				lines = append(lines, pad+strings.TrimRight(prefix, " "))
			}
			lines = append(lines, yamlLines(x, indent+1)...)
		case []any:
			if len(x) == 0 {
				lines = append(lines, pad+prefix+"[]")
				return
			}
			lines = append(lines, pad+strings.TrimRight(prefix, " "))
			for _, item := range x {
				switch it := item.(type) {
				case map[string]any, []any:
					nested := yamlLines(it, indent+1)
					if len(nested) == 0 {
						lines = append(lines, pad+"- []")
						continue
					}
					lines = append(lines, pad+"- "+strings.TrimLeft(nested[0], " "))
					lines = append(lines, nested[1:]...)
				default:
					lines = append(lines, pad+"- "+yamlScalar(it))
				}
			}
		default:
			lines = append(lines, pad+prefix+yamlScalar(value))
		}
	}
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if indent == 0 {
			// The top level reads in the conventional order.
			rank := func(k string) int {
				if i := slices.Index([]string{"openapi", "info", "servers", "security", "tags", "paths", "components"}, k); i >= 0 {
					return i
				}
				return 100
			}
			slices.SortStableFunc(keys, func(a, b string) int { return rank(a) - rank(b) })
		}
		for _, k := range keys {
			emit(k, x[k])
		}
	default:
		emit("", v)
	}
	return lines
}
