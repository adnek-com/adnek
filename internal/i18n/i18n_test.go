package i18n

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
)

func TestFormatting(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{Number(EN, 1234.5, 1), "1,234.5"}, {Number(DE, 1234.5, 1), "1.234,5"}, {Number(DE, -1234567, 0), "-1.234.567"},
		{Number(DE, -0.01, 0), "0"}, {Number(DE, 5.5, -1), "5,5"},
		{Date(DE, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "Mon 2 Jan 2006"), "Fr., 11.12.2026"},
		{Date(EN, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC), "Mon 2 Jan 2006"), "Fri 11 Dec 2026"},
		{Date(DE, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "January 2006"), "März 2026"},
		{T(EN, "2|range start"), "2"}, {T(DE, "Page %d of %d", 1, 2), "Seite 1 von 2"},
		{FromAcceptLanguage("en-US,en;q=0.9,de;q=0.8"), "en"}, {FromAcceptLanguage("fr, de-DE;q=0.7"), "de"},
		{FromAcceptLanguage("fr"), ""}, {Lang("de-AT"), "de"}, {Lang(""), "en"},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestMessage(t *testing.T) {
	for in, want := range map[string]string{
		"site not found":                                    "Website nicht gefunden",
		"range must not exceed 366 days":                    "Der Zeitraum darf 366 Tage nicht überschreiten",
		`unknown metric "nope"`:                             `Unbekannte Metrik "nope"`,
		`filter "country": op "eq" needs exactly one value`: `Filter "country": Operator "eq" braucht genau einen Wert`,
		"block 2: a chart takes one metric":                 "Block 2: Ein Diagramm nimmt eine Metrik",
		"expected required property name to be present":     "Pflichtfeld name fehlt",
		"Unprocessable Entity":                              "Eingabe ungültig",
		"something nobody translated":                       "something nobody translated",
	} {
		if got := Message(DE, in); got != want {
			t.Errorf("Message(%q) = %q, want %q", in, got, want)
		}
		if got := Message(EN, in); got != in {
			t.Errorf("English changed %q to %q", in, got)
		}
	}
}

// Every German entry keeps the English key's verbs, in order unless indexed.
func TestSameVerbs(t *testing.T) {
	for k, v := range de {
		kv, vv := verb.FindAllString(k, -1), verb.FindAllString(v, -1)
		if len(kv) != len(vv) {
			t.Errorf("%q → %q: verbs %v vs %v", k, v, kv, vv)
		}
	}
}

// scan collects the string literals that the patterns' first group matches in files under root.
func scan(t *testing.T, root string, ext []string, pats ...*regexp.Regexp) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasSuffix(p, "_test.go") || !hasExt(p, ext) {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for _, re := range pats {
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				s, err := strconv.Unquote(`"` + m[1] + `"`)
				if err != nil {
					s = m[1]
				}
				found[s] = p
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func hasExt(p string, ext []string) bool {
	for _, e := range ext {
		if strings.HasSuffix(p, e) {
			return true
		}
	}
	return false
}

const lit = `"((?:[^"\\\n]|\\.)*)"`

// TestKeysTranslated: every key the server's message code uses has a German entry (the web's en/de typecheck).
func TestKeysTranslated(t *testing.T) {
	keys := scan(t, "..", []string{".go", ".html"},
		regexp.MustCompile(`i18n\.T\([^,()]+,\s*`+lit),
		regexp.MustCompile(`i18n\.Date\([^,()]+,[^,]+,\s*`+lit),
		regexp.MustCompile(`\b[lno]\.t\(`+lit),
		regexp.MustCompile(`\{\{t \S+ `+lit),
	)
	if len(keys) < 50 {
		t.Fatalf("found only %d keys; is the scan broken?", len(keys))
	}
	for k, file := range keys {
		if _, ok := de[k]; !ok {
			t.Errorf("%s: no German for %q", file, k)
		}
	}
}

// TestAPIErrorsTranslated: every literal API error text has a German entry.
func TestAPIErrorsTranslated(t *testing.T) {
	end := `\s*[,)]`
	keys := map[string]string{}
	for _, dir := range []string{"../api", "../semantic", "../notify", "../sso", "../iam"} {
		for k, f := range scan(t, dir, []string{".go"},
			regexp.MustCompile(`huma\.(?:Error\d+\w*|NewError)\((?:http\.Status\w+,\s*)?`+lit+end),
			regexp.MustCompile(`problem\([^,()]+,\s*[^,()]+,\s*`+lit+end),
			regexp.MustCompile(`\binvalid\(`+lit+end),
			regexp.MustCompile(`errNotFound\(`+lit+`\)`),
			regexp.MustCompile(`authz\.Reason\w+:\s*`+lit),
			regexp.MustCompile(`fmt\.Errorf\("%w: ([^"]*)", ErrInvalidInput`),
		) {
			keys[k] = f
		}
	}
	if len(keys) < 150 {
		t.Fatalf("found only %d error texts; is the scan broken?", len(keys))
	}
	for k, file := range keys {
		if strings.Trim(verb.ReplaceAllString(k, ""), " :") == "" || strings.HasSuffix(k, " ") || strings.HasSuffix(k, "(") {
			continue // a verb only, or the start of a concatenation
		}
		if _, ok := de[k]; !ok && Message(DE, k) == k {
			t.Errorf("%s: no German for %q", file, k)
		}
	}
}

// TestCatalogNamesMatchWeb: metric and dimension names have German, the same as the web's de.ts where the web has
// the name (one source of truth per name; the web translates /api/v1/catalog names client-side).
func TestCatalogNamesMatchWeb(t *testing.T) {
	b, err := os.ReadFile("../../web/src/lib/i18n/de.ts")
	if err != nil {
		t.Skip("web catalog not found:", err)
	}
	web := map[string]string{}
	entry := regexp.MustCompile(`(?m)^\s*(?:'((?:[^'\\]|\\.)*)'|([A-Za-z_]\w*))\s*:\s*\n?\s*'((?:[^'\\]|\\.)*)',`)
	for _, m := range entry.FindAllStringSubmatch(string(b), -1) {
		k := m[1] + m[2]
		web[strings.ReplaceAll(k, `\'`, "'")] = strings.ReplaceAll(m[3], `\'`, "'")
	}
	if len(web) < 500 {
		t.Fatalf("parsed only %d web entries", len(web))
	}
	cat := semantic.DefaultCatalog()
	var names []string
	for _, m := range cat.Metrics() {
		names = append(names, m.Name)
	}
	for _, d := range cat.Dimensions() {
		names = append(names, d.Name)
	}
	for _, n := range names {
		g, ok := de[n]
		switch {
		case !ok:
			t.Errorf("catalog name %q has no German", n)
		case web[n] != "" && web[n] != g:
			t.Errorf("catalog name %q: server %q, web %q", n, g, web[n])
		}
	}
}
