// Package bots recognises bots, crawlers, link previews and scripts by their user agent.
//
// The list is crawler-user-agents (MIT, github.com/monperrus/crawler-user-agents, data/LICENSE), vendored unmodified
// in data/crawler-user-agents.json and embedded in the binary, so classification is offline. Update it before a
// release with `make bots` (commit 110f96ca6c24, 2026-12-13: 1520 patterns). A few heuristics catch what the list
// does not know yet (any "...bot" token, "crawler", "headless", curl).
//
// The patterns are compiled once into one matcher: every pattern has a literal it must contain, indexed by one of its
// trigrams, so a user agent costs one hash probe per byte plus a check of the few candidates (BenchmarkClassify: a
// few microseconds), instead of 1520 regular expressions.
package bots

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
)

// Categories returned by Classify.
const (
	NoUA       = "no_ua"      // empty user agent
	AI         = "ai"         // AI crawlers and AI agents fetching for a user
	Search     = "search"     // search engine crawlers
	Preview    = "preview"    // link previews of chat apps and social networks
	Monitor    = "monitor"    // uptime and performance monitors
	Automation = "automation" // headless browsers, HTTP libraries, command-line tools
	Crawler    = "crawler"    // SEO, ads, scanners, archives, feeds and other crawlers
)

// Categories lists every category, in the order of tagCategory's priority.
var Categories = []string{NoUA, AI, Search, Preview, Monitor, Automation, Crawler}

//go:embed data/crawler-user-agents.json
var listJSON []byte

// tagCategory maps the list's tags to a category; a pattern with several tags takes the first in this order.
var tagCategory = []struct{ tag, cat string }{
	{"ai-crawler", AI}, {"ai-user-fetch", AI},
	{"search-engine", Search},
	{"social-preview", Preview},
	{"monitoring", Monitor},
	{"browser-automation", Automation}, {"http-library", Automation},
}

type pattern struct {
	lit string         // a literal every match contains
	off int            // offset of the indexed trigram in lit
	re  *regexp.Regexp // nil: the pattern is lit itself
	cat string
}

type matcher struct {
	index    map[uint32][]*pattern // trigram of lit -> patterns
	seen     [1 << 16 / 64]uint64  // hashed trigrams of index: rejects most probes without a map lookup
	fallback []*pattern            // patterns without a literal of 3+ bytes: run as regexps on every user agent
}

var list = sync.OnceValue(func() *matcher {
	var entries []struct {
		Pattern string   `json:"pattern"`
		Tags    []string `json:"tags"`
	}
	if err := json.Unmarshal(listJSON, &entries); err != nil {
		panic("bots: embedded list: " + err.Error()) // covered by TestList
	}
	m := &matcher{index: map[uint32][]*pattern{}}
	var ps []*pattern
	for _, e := range entries {
		re, err := regexp.Compile(e.Pattern)
		if err != nil {
			continue // RE2 lacks a feature the pattern uses (none today, TestList)
		}
		cat := Crawler
	tags:
		for _, tc := range tagCategory {
			for _, t := range e.Tags {
				if t == tc.tag {
					cat = tc.cat
					break tags
				}
			}
		}
		parsed, _ := syntax.Parse(e.Pattern, syntax.Perl) // compiled above, so it parses
		branches := []*syntax.Regexp{parsed}
		if parsed.Op == syntax.OpAlternate { // "Chirp|gotosocial": one entry per branch, each with its literal
			branches = parsed.Sub
		}
		var bps []*pattern
		for _, b := range branches {
			p := &pattern{lit: required(b), re: re, cat: cat}
			if len(branches) == 1 && b.Op == syntax.OpLiteral && b.Flags&syntax.FoldCase == 0 {
				p.re = nil
			}
			if len(p.lit) < 3 {
				bps = nil
				break
			}
			bps = append(bps, p)
		}
		if bps == nil {
			m.fallback = append(m.fallback, &pattern{re: re, cat: cat})
			continue
		}
		ps = append(ps, bps...)
	}
	// Index every literal by its trigram shared with the fewest other literals, so candidate lists stay short.
	freq := map[uint32]int{}
	for _, p := range ps {
		for i := 0; i+3 <= len(p.lit); i++ {
			freq[trigram(p.lit[i:])]++
		}
	}
	for _, p := range ps {
		for i := 1; i+3 <= len(p.lit); i++ {
			if freq[trigram(p.lit[i:])] < freq[trigram(p.lit[p.off:])] {
				p.off = i
			}
		}
		k := trigram(p.lit[p.off:])
		m.index[k] = append(m.index[k], p)
		h := hash(k)
		m.seen[h/64] |= 1 << (h % 64)
	}
	return m
})

func trigram(s string) uint32 { return uint32(s[0])<<16 | uint32(s[1])<<8 | uint32(s[2]) }

func hash(k uint32) uint32 { return (k * 2654435761) >> 16 }

// required returns the longest literal that every match of re contains ("" if there is none).
func required(re *syntax.Regexp) string {
	switch re.Op {
	case syntax.OpLiteral:
		if re.Flags&syntax.FoldCase != 0 {
			return ""
		}
		return string(re.Rune)
	case syntax.OpCapture, syntax.OpPlus:
		return required(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min >= 1 {
			return required(re.Sub[0])
		}
	case syntax.OpConcat:
		best := ""
		for _, s := range re.Sub {
			if l := required(s); len(l) > len(best) {
				best = l
			}
		}
		return best
	}
	return ""
}

// match returns the category of the first list pattern ua matches, or "".
func (m *matcher) match(ua string) string {
	for i := 0; i+3 <= len(ua); i++ {
		k := trigram(ua[i:])
		if h := hash(k); m.seen[h/64]&(1<<(h%64)) == 0 {
			continue
		}
		for _, p := range m.index[k] {
			if s := i - p.off; s >= 0 && strings.HasPrefix(ua[s:], p.lit) && (p.re == nil || p.re.MatchString(ua)) {
				return p.cat
			}
		}
	}
	for _, p := range m.fallback {
		if p.re.MatchString(ua) {
			return p.cat
		}
	}
	return ""
}

// Classify returns the category of a bot user agent, or "" for a browser (or an app).
func Classify(ua string) string {
	if strings.TrimSpace(ua) == "" {
		return NoUA
	}
	if c := list().match(ua); c != "" {
		return c
	}
	return heuristic(ua)
}

// heuristicSubstrings mark a bot anywhere in the lower-cased user agent; they never occur in browser user agents.
var heuristicSubstrings = []struct{ s, cat string }{
	{"crawler", Crawler}, {"spider", Crawler}, {"headless", Automation}, {"curl/", Automation},
	{"wget/", Automation}, {"python-requests", Automation}, {"web preview", Preview},
}

// heuristic catches bots the list does not know yet. Words ending in bot and preview are checked per token, so
// phones like CUBOT and beta browsers that say "Preview" are not dropped.
func heuristic(ua string) string {
	ua = strings.ToLower(ua)
	for _, h := range heuristicSubstrings {
		if strings.Contains(ua, h.s) {
			return h.cat
		}
	}
	// Tokens (letters and digits): googlebot, bingbot, slackbot, bot; bingpreview, skypeuripreview.
	for _, tok := range strings.FieldsFunc(ua, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
		switch {
		case tok != "cubot" && (strings.HasSuffix(tok, "bot") || strings.HasSuffix(tok, "bots")):
			return Crawler
		case tok != "preview" && strings.HasSuffix(tok, "preview"):
			return Preview
		}
	}
	return ""
}
