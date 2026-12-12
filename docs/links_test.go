// Package docs_test checks the repository's Markdown: every relative link points at an existing file and every
// #fragment at a heading (GitHub slug rules) or an explicit <a id>/<a name> of the target file, and the public docs stay
// within their scope (TestPublicDocsScope). Run: go test ./docs/
package docs_test

import (
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	linkRE    = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	headingRE = regexp.MustCompile(`^#{1,6}\s+(.*)`)
	mdLinkRE  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	htmlRE    = regexp.MustCompile(`<[^>]+>`)
	slugDrop  = regexp.MustCompile(`[^\p{L}\p{N}\- _]`)
	anchorRE  = regexp.MustCompile(`<a (?:name|id)="([^"]+)"`)
)

// slug is GitHub's heading anchor: lower case, punctuation dropped, spaces to hyphens.
func slug(h string) string {
	h = htmlRE.ReplaceAllString(mdLinkRE.ReplaceAllString(h, "$1"), "")
	return strings.ReplaceAll(slugDrop.ReplaceAllString(strings.ToLower(strings.TrimSpace(h)), ""), " ", "-")
}

// lines returns the lines of a Markdown file outside fenced code blocks, with their 1-based numbers.
func lines(b []byte) map[int]string {
	out, fenced := map[int]string{}, false
	for i, l := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			out[i+1] = l
		}
	}
	return out
}

func anchors(b []byte) map[string]bool {
	set := map[string]bool{}
	for _, l := range lines(b) {
		if m := headingRE.FindStringSubmatch(l); m != nil {
			base := slug(m[1])
			k := base
			for i := 1; set[k]; i++ {
				k = fmt.Sprintf("%s-%d", base, i)
			}
			set[k] = true
		}
		for _, a := range anchorRE.FindAllStringSubmatch(l, -1) {
			set[a[1]] = true
		}
	}
	return set
}

// markdownFiles lists the repository's Markdown files (no dependencies, build output, dot directories or runtime data).
func markdownFiles(t *testing.T) []string {
	t.Helper()
	root := ".."
	var files []string
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		skip := d.Name() == "node_modules" || d.Name() == "dist" || (strings.HasPrefix(d.Name(), ".") && p != root) ||
			(d.Name() == "data" && filepath.Dir(p) == root)
		if d.IsDir() && skip {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.HasSuffix(p, ".md") {
			files = append(files, p)
		}
		return nil
	})
	if len(files) < 20 {
		t.Fatalf("found only %d Markdown files", len(files))
	}
	return files
}

// TestPublicDocsScope keeps the public documentation self-contained: no Markdown file links to internal material
// outside the repository, and the user-facing pages (docs/ and the community files at the root) describe adnek on its
// own terms. Other products' names appear only on the one compatibility page, which documents the compatible
// tracking endpoint (nominative use).
func TestPublicDocsScope(t *testing.T) {
	compat := filepath.Join("..", "docs", "tracking", "compatibility.md")
	public := map[string]bool{}
	for _, f := range []string{"README.md", "CONTRIBUTING.md", "SECURITY.md", "SUPPORT.md", "CODE_OF_CONDUCT.md", "AGENTS.md", "CLAUDE.md"} {
		public[filepath.Join("..", f)] = true
	}
	for _, f := range markdownFiles(t) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		lower := strings.ToLower(string(b))
		for _, banned := range []string{"dev-docs", "adnek-internal"} {
			if strings.Contains(lower, banned) {
				t.Errorf("%s mentions %q: internal documents are not part of the public repository", f, banned)
			}
		}
		if f == compat || !(public[f] || strings.HasPrefix(f, filepath.Join("..", "docs")+string(filepath.Separator))) {
			continue
		}
		for _, name := range []string{"matomo", "piwik"} {
			if strings.Contains(lower, name) {
				t.Errorf("%s mentions %q: only docs/tracking/compatibility.md names other products", f, name)
			}
		}
	}
	if b, err := os.ReadFile(compat); err != nil || !strings.Contains(string(b), "not affiliated with or endorsed by") {
		t.Errorf("%s must exist and end with the trademark notice (err %v)", compat, err)
	}
}

func TestMarkdownLinks(t *testing.T) {
	files := markdownFiles(t)
	cache := map[string]map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for n, l := range lines(b) {
			for _, m := range linkRE.FindAllStringSubmatch(l, -1) {
				u := m[1]
				if (strings.Contains(u, ":") && !strings.HasPrefix(u, "#")) || strings.HasPrefix(u, "/") || strings.HasPrefix(u, "<") {
					continue // absolute URLs, mailto:, root-relative (site) paths
				}
				p, frag, _ := strings.Cut(u, "#")
				target := f
				if p != "" {
					dec, err := url.PathUnescape(p)
					if err != nil {
						dec = p
					}
					target = filepath.Join(filepath.Dir(f), dec)
					if _, err := os.Stat(target); err != nil {
						t.Errorf("%s:%d: missing link target %s", f, n, u)
						continue
					}
				}
				if frag == "" || !strings.HasSuffix(target, ".md") {
					continue
				}
				a, ok := cache[target]
				if !ok {
					tb, err := os.ReadFile(target)
					if err != nil {
						t.Fatal(err)
					}
					a = anchors(tb)
					cache[target] = a
				}
				if !a[frag] {
					t.Errorf("%s:%d: no heading or anchor for %s", f, n, u)
				}
			}
		}
	}
}
