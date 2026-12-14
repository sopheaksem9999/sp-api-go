package exporters_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/modules/exporters"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func opts() exporters.Options {
	return exporters.Options{AppName: "Golden", BaseURL: "http://localhost", APIPrefix: "api/v1", LoginAPI: "/api/v1/rpc/ping"}
}

// The fixtures are what the PHP BrunoEmitter / PostmanEmitter produce for the
// same OpenAPI document (testdata/php_export_generator.php.txt).
func TestBrunoMatchesPHP(t *testing.T) {
	spec := read(t, "php_openapi.json")
	for label, regen := range map[string][]string{"default": nil, "regen": {"products"}} {
		var want map[string]string
		if err := json.Unmarshal(read(t, "bruno_"+label+".json"), &want); err != nil {
			t.Fatal(err)
		}
		o := opts()
		o.Regen = regen
		got, _, err := exporters.ExportBruno(spec, nil, o)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) {
			t.Fatalf("%s: %d files, PHP %d", label, len(got), len(want))
		}
		for path, content := range want {
			if got[path] != content {
				t.Errorf("%s: %s differs\n--- go\n%s\n--- php\n%s", label, path, got[path], content)
			}
		}
	}
}

func TestPostmanMatchesPHP(t *testing.T) {
	spec := read(t, "php_openapi.json")
	for label, regen := range map[string][]string{"default": nil, "regen": {"products"}} {
		var want map[string]any
		if err := json.Unmarshal(read(t, "postman_"+label+".json"), &want); err != nil {
			t.Fatal(err)
		}
		o := opts()
		o.Regen = regen
		got, _, err := exporters.ExportPostman(spec, nil, o)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(got)
		var round map[string]any
		_ = json.Unmarshal(raw, &round)
		if !reflect.DeepEqual(round, want) {
			t.Errorf("%s: collection differs from PHP\n go: %s\n php: %s", label, raw, read(t, "postman_"+label+".json"))
		}
	}
}

func TestBuildClassifiesAgainstAnExistingCollection(t *testing.T) {
	spec := read(t, "php_openapi.json")
	var want struct {
		Files   map[string]string `json:"files"`
		Added   []string          `json:"added"`
		Skipped []string          `json:"skipped"`
		Regen   []string          `json:"regenerated"`
	}
	if err := json.Unmarshal(read(t, "bruno_merge.json"), &want); err != nil {
		t.Fatal(err)
	}
	existing := map[string]string{
		"products/List Products.bru": "meta {\n  name: List Products\n}\n",
		"environments/Local.bru":     "vars {\n  baseUrl: x\n}\n",
	}
	o := opts()
	o.Regen = []string{"notes"}
	got, res, err := exporters.ExportBruno(spec, existing, o)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Added, want.Added) || !reflect.DeepEqual(res.Skipped, want.Skipped) || len(res.Regenerated) != len(want.Regen) {
		t.Fatalf("classification: added %v skipped %v regenerated %v\nphp: %v %v %v", res.Added, res.Skipped, res.Regenerated, want.Added, want.Skipped, want.Regen)
	}
	if !reflect.DeepEqual(got, want.Files) {
		t.Fatalf("merged files differ from PHP:\n%v\n%v", got, want.Files)
	}
	if got["environments/Local.bru"] != "vars {\n  baseUrl: x\n}\n\nvars:secret [\n  authToken\n]\n" {
		t.Fatalf("an existing environment only gains the authToken secret: %q", got["environments/Local.bru"])
	}
}
