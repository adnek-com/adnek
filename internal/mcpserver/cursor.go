package mcpserver

import (
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

// query's cursor (MCP concept §7: query with a cursor instead of a 1000-row cap): an opaque, signed token bound to the
// credential, the org and the hash of the call's arguments, holding the offset of the next page.

// window returns rows[offset:offset+n], empty past the end.
func window(rows [][]any, offset, n int) [][]any {
	if offset >= len(rows) {
		return [][]any{}
	}
	return rows[offset:min(offset+n, len(rows))]
}

// stableSort makes q's order total, so pages of a query never overlap or skip rows: the default order made explicit
// (date with an interval, else the first metric descending), then the date and the dimensions as tie-breakers, as
// far as the five sort fields allow.
func stableSort(q semantic.Query) []semantic.Sort {
	out := slices.Clone(q.Sort)
	if len(out) == 0 {
		if q.Interval != "" {
			out = []semantic.Sort{{Field: "date"}}
		} else if len(q.Metrics) > 0 {
			out = []semantic.Sort{{Field: q.Metrics[0], Desc: true}}
		}
	}
	keys := q.Dimensions
	if q.Interval != "" {
		keys = append([]string{"date"}, keys...)
	}
	for _, k := range keys {
		if len(out) < 5 && !slices.ContainsFunc(out, func(s semantic.Sort) bool { return s.Field == k }) {
			out = append(out, semantic.Sort{Field: k})
		}
	}
	return out
}

// cursorArgs are the arguments of a query call without its cursor (what a cursor is bound to).
func cursorArgs(raw json.RawMessage) json.RawMessage {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	delete(m, "cursor")
	b, _ := json.Marshal(m)
	return b
}

// cursor signs (credential, query hash, offset): the next page of exactly this query for exactly this caller.
func (t tools) cursor(p authz.Principal, argsHash string, offset int) string {
	payload := strings.Join([]string{"c1", string(p.Cred.Type), strconv.FormatInt(p.Cred.ID, 10), strconv.FormatUint(uint64(p.OrgID), 10),
		argsHash, strconv.Itoa(offset)}, "|")
	return base64.RawURLEncoding.EncodeToString([]byte(payload)) + "." + base64.RawURLEncoding.EncodeToString(t.sign(payload))
}

// checkCursor verifies a cursor for this caller and query and returns its offset.
func (t tools) checkCursor(c string, p authz.Principal, argsHash string) (int, error) {
	bad := errors.New("invalid cursor: pass next_cursor unchanged, with exactly the arguments of the call that returned it")
	enc, sig, ok := strings.Cut(c, ".")
	raw, err1 := base64.RawURLEncoding.DecodeString(enc)
	mac, err2 := base64.RawURLEncoding.DecodeString(sig)
	if !ok || err1 != nil || err2 != nil || !hmac.Equal(mac, t.sign(string(raw))) {
		return 0, bad
	}
	f := strings.Split(string(raw), "|")
	if len(f) != 6 || f[0] != "c1" || f[1] != string(p.Cred.Type) || f[2] != strconv.FormatInt(p.Cred.ID, 10) ||
		f[3] != strconv.FormatUint(uint64(p.OrgID), 10) || f[4] != argsHash {
		return 0, bad
	}
	n, err := strconv.Atoi(f[5])
	if err != nil || n <= 0 || n >= maxPagedRows {
		return 0, bad
	}
	return n, nil
}
