package semantic

import (
	"net/url"
	"regexp"
	"strings"
)

// Segment strings use the Matomo segment syntax of the web UI's `f` URL param (design-system §5.5), the same
// grammar web/src/lib/filters.ts parses: == != =@ !@ =^ =~, "," = OR, ";" = AND, values percent-encoded.
// OR is only supported between values of one dimension and operator; negative operators combine with ";".

var segmentTerm = regexp.MustCompile(`^([A-Za-z0-9_.]+)(==|!=|=@|!@|=\^|=~)(.*)$`)

// segmentOps maps operator tokens to API ops (single value, multi value). =~ (regex) has none.
var segmentOps = map[string][2]string{
	"==": {"eq", "in"}, "!=": {"neq", "not_in"}, "=@": {"contains"}, "!@": {"not_contains"}, "=^": {"starts_with"},
}

// ParseSegment turns a segment string into query filters (ANDed). Dimensions must be in the catalog (or
// props.<key>). Errors wrap ErrInvalidQuery.
func (c *Catalog) ParseSegment(segment string) ([]Filter, error) {
	type chip struct {
		dim, tok string
		values   []string
	}
	var chips []chip
	if strings.TrimSpace(segment) == "" {
		return nil, nil
	}
	for group := range strings.SplitSeq(segment, ";") {
		var dim, tok string
		var values []string
		for t := range strings.SplitSeq(group, ",") {
			m := segmentTerm.FindStringSubmatch(t)
			if m == nil {
				return nil, invalid("cannot read segment term %q", t)
			}
			v, err := url.PathUnescape(m[3])
			if err != nil {
				return nil, invalid("bad encoding in segment term %q", t)
			}
			if dim == "" {
				dim, tok = m[1], m[2]
			} else if m[1] != dim || m[2] != tok {
				return nil, invalid("OR is only supported between values of one dimension and operator")
			}
			values = append(values, v)
		}
		negative := tok == "!=" || tok == "!@"
		if negative && len(values) > 1 {
			return nil, invalid(`negative segment terms combine with ";" (AND), not ","`)
		}
		// country!=DE;country!=AT is one filter "country not in DE, AT".
		if n := len(chips); n > 0 && negative && chips[n-1].dim == dim && chips[n-1].tok == tok {
			chips[n-1].values = append(chips[n-1].values, values...)
			continue
		}
		chips = append(chips, chip{dim, tok, values})
	}
	out := make([]Filter, len(chips))
	for i, ch := range chips {
		if _, _, ok := c.dimension(ch.dim); !ok {
			return nil, invalid("unknown dimension %q in segment", ch.dim)
		}
		ops, ok := segmentOps[ch.tok]
		switch {
		case !ok:
			return nil, invalid("regular expressions (=~) are not supported")
		case len(ch.values) > 1 && ops[1] == "":
			return nil, invalid("operator %s takes one value", ch.tok)
		case len(ch.values) > 1:
			out[i] = Filter{Dimension: ch.dim, Op: ops[1], Values: ch.values}
		default:
			out[i] = Filter{Dimension: ch.dim, Op: ops[0], Values: ch.values}
		}
	}
	return out, nil
}
