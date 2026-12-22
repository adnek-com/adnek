package collector

import (
	"maps"
	"net/url"
	"strings"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// stripParams removes credentials (user:pass@) and the query parameters the site does not store (defaults + its own
// list) from a URL's query and from a parameter-style fragment (#a=1&b=2, #!a=1 or #/route?a=1, as OAuth and hash
// routers use), then applies the site's URL rewrite rules (sites.Privacy.RewriteURL, cut to maxURL). Rules see the
// stripped URL only, so none can move a removed value into the path. Parameters may be separated by & or ;. It works
// on the raw string, so everything else stays byte-for-byte as sent. Every stored URL (page, referrer, link target,
// URL-valued props) passes through it.
func stripParams(raw string, p sites.Privacy) string {
	return clip.Bytes(p.RewriteURL(removeParams(stripUserinfo(raw), p)), maxURL)
}

func removeParams(raw string, p sites.Privacy) string {
	base, frag, hasFrag := strings.Cut(raw, "#")
	if path, query, ok := strings.Cut(base, "?"); ok {
		base = joinNonEmpty(path, "?", filterParams(query, p))
	}
	if !hasFrag {
		return base
	}
	if fpath, fquery, ok := strings.Cut(frag, "?"); ok {
		frag = joinNonEmpty(fpath, "?", filterParams(fquery, p))
	} else if strings.Contains(frag, "=") {
		frag = filterParams(frag, p)
	}
	return joinNonEmpty(base, "#", frag)
}

// stripUserinfo drops "user:pass@" from the authority of scheme://user:pass@host/...
func stripUserinfo(raw string) string {
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		return raw
	}
	end := strings.IndexAny(rest, "/?#")
	if end < 0 {
		end = len(rest)
	}
	if at := strings.LastIndexByte(rest[:end], '@'); at >= 0 {
		return scheme + "://" + rest[at+1:]
	}
	return raw
}

// filterParams drops the stripped parameters of a query, keeping the other pairs with the separator before them.
func filterParams(query string, p sites.Privacy) string {
	var b strings.Builder
	sep := ""
	for query != "" {
		kv, next := query, ""
		if i := strings.IndexAny(query, "&;"); i >= 0 {
			kv, next = query[:i], query[i:i+1]
			query = query[i+1:]
		} else {
			query = ""
		}
		if kv != "" && !strips(kv, p) {
			if b.Len() > 0 {
				b.WriteString(sep)
			}
			b.WriteString(kv)
		}
		sep = next
	}
	return b.String()
}

// strips reports whether the parameter kv is removed: its decoded name, without a leading ! or / (hash-bang
// fragments), or any part of an array-style name (user[email]) is a stripped name.
func strips(kv string, p sites.Privacy) bool {
	name, _, _ := strings.Cut(kv, "=")
	if dec, err := url.QueryUnescape(name); err == nil {
		name = dec
	}
	name = strings.TrimLeft(name, "!/")
	if p.StripsParam(name) {
		return true
	}
	for part := range strings.FieldsFuncSeq(name, func(r rune) bool { return r == '[' || r == ']' }) {
		if p.StripsParam(part) {
			return true
		}
	}
	return false
}

func joinNonEmpty(a, sep, b string) string {
	if b == "" {
		return a
	}
	return a + sep + b
}

// urlProps are the props that carry URLs (content tracking: the clicked target and the piece, often an image or
// link URL; Matomo's c_t and c_p map onto them).
var urlProps = []string{event.PropContentPiece, event.PropContentTarget}

// stripProps applies stripParams to the URL-valued props, on a copy when anything changes.
func stripProps(props map[string]string, p sites.Privacy) map[string]string {
	copied := false
	for _, k := range urlProps {
		v, ok := props[k]
		if !ok {
			continue
		}
		if s := stripParams(v, p); s != v {
			if !copied {
				props, copied = maps.Clone(props), true
			}
			props[k] = s
		}
	}
	return props
}
