// Package i18n is the server's text catalog in English and German: alert and
// report emails, channel messages, PDF labels and API error texts. Like the web catalog, the English text is the
// key and de.go maps it to German; a missing German entry falls back to English. Keys may hold fmt verbs
// ("site %d is not a site of this organization"); German may reorder them with explicit indexes (%[2]s).
// Tests check that every key the code uses has a German entry and that catalog names match web/src/lib/i18n/de.ts.
package i18n

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Languages.
const (
	EN = "en"
	DE = "de"
)

// Lang maps a locale ("de", "de-AT", "en-GB", "") to a supported language; anything not German is English.
func Lang(locale string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(locale)), "de") {
		return DE
	}
	return EN
}

// FromAcceptLanguage picks en or de from an Accept-Language header by q-value; "" when it names neither.
func FromAcceptLanguage(h string) string {
	best, bestQ := "", -1.0
	for _, part := range strings.Split(h, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		primary, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if (primary == EN || primary == DE) && q > bestQ && q > 0 {
			best, bestQ = primary, q
		}
	}
	return best
}

// T returns key in lang, formatted with args when there are any. Like the web catalog, "|" disambiguates keys
// with the same English: the English is the part before it ("2|range start").
func T(lang, key string, args ...any) string {
	f, ok := "", false
	if lang == DE {
		f, ok = de[key]
	}
	if !ok {
		f, _, _ = strings.Cut(key, "|")
	}
	if len(args) == 0 {
		return f
	}
	return fmt.Sprintf(f, args...)
}

// N is T with a count: key one for n == 1, else other (English and German share this rule).
func N(lang string, n int, one, other string, args ...any) string {
	if n == 1 {
		return T(lang, one, args...)
	}
	return T(lang, other, args...)
}

// Number formats v with dec decimals and the language's separators: 1,234.5 (en) or 1.234,5 (de).
func Number(lang string, v float64, dec int) string {
	s := strconv.FormatFloat(math.Abs(v), 'f', dec, 64)
	intPart, frac, _ := strings.Cut(s, ".")
	sep, point := ",", "."
	if lang == DE {
		sep, point = ".", ","
	}
	var b strings.Builder
	if v < 0 && strings.Trim(s, "0.") != "" {
		b.WriteByte('-')
	}
	for i, c := range intPart {
		if i > 0 && (len(intPart)-i)%3 == 0 {
			b.WriteString(sep)
		}
		b.WriteRune(c)
	}
	if frac != "" {
		b.WriteString(point + frac)
	}
	return b.String()
}

// German day and month names for Date (Go formats them in English). Full names come first: the replacer tries
// its pairs in order at each position.
var deNames = strings.NewReplacer(
	"January", "Januar", "February", "Februar", "March", "März", "June", "Juni", "July", "Juli",
	"October", "Oktober", "December", "Dezember",
	"Monday", "Montag", "Tuesday", "Dienstag", "Wednesday", "Mittwoch", "Thursday", "Donnerstag", "Friday", "Freitag",
	"Saturday", "Samstag", "Sunday", "Sonntag",
	"Mon", "Mo.", "Tue", "Di.", "Wed", "Mi.", "Thu", "Do.", "Fri", "Fr.", "Sat", "Sa.", "Sun", "So.",
	"Mar", "Mär", "May", "Mai", "Oct", "Okt", "Dec", "Dez",
)

// Date formats t with a Go layout that is itself a catalog key ("Mon 2 Jan 2006" → "Mon, 02.01.2006"), with
// German day and month names.
func Date(lang string, t time.Time, layout string) string {
	s := t.Format(T(lang, layout))
	if lang == DE {
		s = deNames.Replace(s)
	}
	return s
}

// verb matches a fmt verb in a key (with an optional argument index, flags, width and precision).
var verb = regexp.MustCompile(`%(\[\d+\])?[-+# 0]*\d*(\.\d+)?[dsqvfgw]`)

type pattern struct {
	re  *regexp.Regexp
	key string
}

var (
	patternsOnce sync.Once
	patterns     []pattern
)

// compile turns every error key with verbs into an anchored regular expression, most specific first.
func compile() {
	for k := range deErrors {
		if !verb.MatchString(k) || strings.TrimSpace(verb.ReplaceAllString(k, "")) == "" {
			continue
		}
		parts := verb.Split(k, -1)
		for i := range parts {
			parts[i] = regexp.QuoteMeta(parts[i])
		}
		patterns = append(patterns, pattern{regexp.MustCompile("^" + strings.Join(parts, "(.+?)") + "$"), k})
	}
	sort.Slice(patterns, func(i, j int) bool {
		li, lj := len(verb.ReplaceAllString(patterns[i].key, "")), len(verb.ReplaceAllString(patterns[j].key, ""))
		if li != lj {
			return li > lj
		}
		return patterns[i].key < patterns[j].key
	})
}

// Message translates an already formatted English message, such as an API error detail: an exact key, or an
// error key (de_errors.go) with verbs whose arguments are taken from msg (and translated themselves when they are messages). Unknown
// messages stay English.
func Message(lang, msg string) string {
	if lang != DE || msg == "" {
		return msg
	}
	if d, ok := de[msg]; ok {
		return d
	}
	patternsOnce.Do(compile)
	for _, p := range patterns {
		m := p.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		args := make([]any, len(m)-1)
		for i, a := range m[1:] {
			args[i] = Message(lang, a)
		}
		// Every argument is a string now: format the German with %s in place of each verb (keeping indexes).
		f := verb.ReplaceAllStringFunc(de[p.key], func(v string) string {
			if idx := verb.FindStringSubmatch(v)[1]; idx != "" {
				return "%" + idx + "s"
			}
			return "%s"
		})
		return fmt.Sprintf(f, args...)
	}
	return msg
}
