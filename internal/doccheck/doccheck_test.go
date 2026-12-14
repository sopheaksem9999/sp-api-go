// Package doccheck checks the links of the guide in docs/.
package doccheck

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	link    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	heading = regexp.MustCompile(`(?m)^#{1,6}\s+(.+?)\s*$`)
	nonSlug = regexp.MustCompile(`[^a-z0-9 -]`)
)

// slug is VitePress' anchor of a heading.
func slug(h string) string {
	h = strings.ReplaceAll(strings.ToLower(strings.ReplaceAll(h, "`", "")), " ", "-")
	return nonSlug.ReplaceAllString(h, "")
}

func anchors(t *testing.T, path string) map[string]bool {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, m := range heading.FindAllStringSubmatch(string(raw), -1) {
		out[slug(m[1])] = true
	}
	return out
}

// Every relative link and anchor of the guide resolves, and every /guide/ link
// names a page of the PHP docs when that checkout sits next to this repo.
func TestGuideLinksResolve(t *testing.T) {
	pages, err := filepath.Glob("../../docs/*.md")
	if err != nil || len(pages) == 0 {
		t.Fatalf("no docs: %v", err)
	}
	phpGuide := "../../../sp-laravel-api/docs"
	_, noPHP := os.Stat(phpGuide)
	for _, page := range pages {
		raw, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range link.FindAllStringSubmatch(string(raw), -1) {
			target, frag, _ := strings.Cut(m[1], "#")
			switch {
			case strings.HasPrefix(target, "http"):
			case strings.HasPrefix(target, "/guide/"):
				if noPHP == nil {
					if _, err := os.Stat(filepath.Join(phpGuide, target+".md")); err != nil {
						t.Errorf("%s: dead link %s", filepath.Base(page), m[1])
					}
				}
			case strings.HasPrefix(target, "/"):
				// pages of the shared docs site; checked by that site.
			default:
				dest := page
				if target != "" {
					dest = filepath.Join(filepath.Dir(page), strings.TrimSuffix(target, ".md")+".md")
					if _, err := os.Stat(dest); err != nil {
						t.Errorf("%s: dead link %s", filepath.Base(page), m[1])
						continue
					}
				}
				if frag != "" && !anchors(t, dest)[frag] {
					t.Errorf("%s: no heading for %s", filepath.Base(page), m[1])
				}
			}
		}
	}
}
