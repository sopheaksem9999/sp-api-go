package quickstart_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/sopheaksem9999/sp-api-go/examples/quickstart"
)

// docSnippet returns the Go code block of docs/getting-started.md that holds
// `func Options()`.
func docSnippet(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../docs/getting-started.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile("(?s)```go\n(.*?)```").FindAllStringSubmatch(string(raw), -1) {
		if strings.Contains(m[1], "func Options()") {
			return m[1]
		}
	}
	t.Fatal("no `func Options()` code block in docs/getting-started.md")
	return ""
}

// The quick start of the guide is this package: it is compiled by `go build`
// and the guide shows it unchanged, so the snippet cannot drift into code that
// does not build.
func TestTheGuideShowsTheCompiledQuickStart(t *testing.T) {
	src, err := os.ReadFile("quickstart.go")
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(src), "package quickstart\n\n")
	if !ok {
		t.Fatal("quickstart.go has no package clause")
	}
	if strings.TrimSpace(docSnippet(t)) != strings.TrimSpace(body) {
		t.Errorf("docs/getting-started.md and examples/quickstart/quickstart.go differ; keep the guide's block equal to the file below its package clause:\n%s", body)
	}
}

func TestQuickStartListsThePackage(t *testing.T) {
	if got := len(quickstart.Options().Packages); got != 1 {
		t.Errorf("Options().Packages has %d entries, want 1", got)
	}
}
