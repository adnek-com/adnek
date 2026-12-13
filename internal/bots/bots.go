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
	"slices"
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
	lit  string         // a literal every match contains
	off  int            // offset of the indexed trigram in lit
	re   *regexp.Regexp // nil: the pattern is lit itself
	cat  string
	user bool // tagged ai-user-fetch: an AI assistant fetching a page for a person (Identify: AIUser)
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
		user := slices.Contains(e.Tags, "ai-user-fetch")
		parsed, _ := syntax.Parse(e.Pattern, syntax.Perl) // compiled above, so it parses
		branches := []*syntax.Regexp{parsed}
		if parsed.Op == syntax.OpAlternate { // "Chirp|gotosocial": one entry per branch, each with its literal
			branches = parsed.Sub
		}
		var bps []*pattern
		for _, b := range branches {
			p := &pattern{lit: required(b), re: re, cat: cat, user: user}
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
			m.fallback = append(m.fallback, &pattern{re: re, cat: cat, user: user})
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

// match returns the first list pattern ua matches and where its match starts in ua, or nil.
func (m *matcher) match(ua string) (*pattern, int) {
	for i := 0; i+3 <= len(ua); i++ {
		k := trigram(ua[i:])
		if h := hash(k); m.seen[h/64]&(1<<(h%64)) == 0 {
			continue
		}
		for _, p := range m.index[k] {
			if s := i - p.off; s >= 0 && strings.HasPrefix(ua[s:], p.lit) {
				if p.re == nil {
					return p, s
				}
				if loc := p.re.FindStringIndex(ua); loc != nil {
					return p, loc[0]
				}
			}
		}
	}
	for _, p := range m.fallback {
		if loc := p.re.FindStringIndex(ua); loc != nil {
			return p, loc[0]
		}
	}
	return nil, 0
}

// Classify returns the category of a bot user agent, or "" for a browser (or an app).
func Classify(ua string) string {
	_, cat := identify(ua, false)
	return cat
}

// AIUser is a category of Identify only: an AI assistant or agent fetching a page because a person asked it to
// (ChatGPT-User, Claude-User, Perplexity-User, ...). Classify reports these as AI, like the AI crawlers.
const AIUser = "ai_user"

// aiAgents are agents the list tags as browser automation that act for a person (Identify: AIUser).
var aiAgents = []string{"Google-Agent", "Manus-User", "Devin"}

// Identify returns the name and category of a bot user agent, or "", "" for a browser (or an app). The name is the
// product token of the match ("GPTBot", "Googlebot", "curl"; "" without a user agent); the category is Classify's,
// except that AI assistants fetching for a person get AIUser instead of AI.
func Identify(ua string) (name, category string) { return identify(ua, true) }

func identify(ua string, fine bool) (name, category string) {
	if strings.TrimSpace(ua) == "" {
		return "", NoUA
	}
	if p, at := list().match(ua); p != nil {
		name = token(ua, at)
		switch {
		case !fine:
		case p.user, slices.Contains(aiAgents, name):
			return name, AIUser
		}
		return name, p.cat
	}
	at, cat := heuristic(ua)
	if cat == "" {
		return "", ""
	}
	return token(ua, at), cat
}

// token returns the product token of ua around byte offset at: letters, digits, '-', '_' and '.', after skipping
// what is not one (a pattern may start with a space or a parenthesis). At most 64 bytes.
func token(ua string, at int) string {
	isTok := func(c byte) bool {
		return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
	}
	for at < len(ua) && !isTok(ua[at]) {
		at++
	}
	lo, hi := at, at
	for lo > 0 && isTok(ua[lo-1]) {
		lo--
	}
	for hi < len(ua) && isTok(ua[hi]) {
		hi++
	}
	return strings.Trim(ua[lo:min(hi, lo+64)], "-_.")
}

// heuristicSubstrings mark a bot anywhere in the lower-cased user agent; they never occur in browser user agents.
var heuristicSubstrings = []struct{ s, cat string }{
	{"crawler", Crawler}, {"spider", Crawler}, {"headless", Automation}, {"curl/", Automation},
	{"wget/", Automation}, {"python-requests", Automation}, {"web preview", Preview},
}

// heuristic catches bots the list does not know yet and returns where the mark starts in ua. Words ending in bot and
// preview are checked per token, so phones like CUBOT and beta browsers that say "Preview" are not dropped.
func heuristic(ua string) (int, string) {
	b := []byte(ua) // ASCII lower case only: byte offsets stay those of ua
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	ua = string(b)
	for _, h := range heuristicSubstrings {
		if i := strings.Index(ua, h.s); i >= 0 {
			return i, h.cat
		}
	}
	// Tokens (letters and digits): googlebot, bingbot, slackbot, bot; bingpreview, skypeuripreview.
	isSep := func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }
	for i := 0; i < len(ua); {
		for i < len(ua) && isSep(rune(ua[i])) {
			i++
		}
		j := i
		for j < len(ua) && !isSep(rune(ua[j])) {
			j++
		}
		switch tok := ua[i:j]; {
		case tok == "":
		case tok != "cubot" && (strings.HasSuffix(tok, "bot") || strings.HasSuffix(tok, "bots")):
			return i, Crawler
		case tok != "preview" && strings.HasSuffix(tok, "preview"):
			return i, Preview
		}
		i = j
	}
	return 0, ""
}
