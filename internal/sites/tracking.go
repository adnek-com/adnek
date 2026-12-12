package sites

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Custom dimension scopes.
const (
	ScopeVisit  = "visit"
	ScopeAction = "action"
)

// Custom dimension limits (mirrored by CHECK constraints in the custom_dimensions table).
const (
	MaxDimensionName        = 100
	MaxDimensionDescription = 500
	MaxSearchParams         = 20
)

// PropKeyRe is the format of a custom prop key (collector, semantic layer and custom dimensions).
var PropKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

var (
	// ErrDimensionNotFound means the custom dimension does not exist in the given org and site.
	ErrDimensionNotFound = errors.New("custom dimension not found")
	// ErrDimensionExists means the site already has a custom dimension with that name or key.
	ErrDimensionExists = errors.New("a custom dimension with this name or key already exists")
	// ErrInvalidDimension wraps every CustomDimension.Validate error.
	ErrInvalidDimension = errors.New("invalid custom dimension")
)

// CustomDimension names a custom prop of a site and says how reports read it. The
// values are the props the tracker sends with every event (adnek('event', …, {props}), Matomo dimensionN), so a new
// dimension also reports past data.
type CustomDimension struct {
	ID          int64     `json:"id"`
	OrgID       uint32    `json:"-"`
	SiteID      uint32    `json:"site_id"`
	Name        string    `json:"name" doc:"Display name, unique per site (1-100 characters)."`
	Key         string    `json:"key" doc:"The prop key the tracker sends, e.g. plan or dimension1 (letters, digits, _ . -, max 64)."`
	Scope       string    `json:"scope" enum:"visit,action" doc:"action: the value of each action; visit: the visit's first non-empty value, for visit-level breakdowns."`
	Description string    `json:"description" doc:"What the dimension means (max 500 characters)."`
	Active      bool      `json:"active" doc:"Inactive dimensions are hidden from reports; their data stays."`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DimensionID is the semantic dimension id of d: props.<key> (action) or visit_props.<key> (visit).
func (d CustomDimension) DimensionID() string {
	if d.Scope == ScopeVisit {
		return "visit_props." + d.Key
	}
	return "props." + d.Key
}

// Validate trims the text fields in place and checks all fields; errors wrap ErrInvalidDimension.
func (d *CustomDimension) Validate() error {
	d.Name, d.Key, d.Description = strings.TrimSpace(d.Name), strings.TrimSpace(d.Key), strings.TrimSpace(d.Description)
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidDimension, fmt.Sprintf(format, a...))
	}
	switch {
	case d.Name == "" || utf8.RuneCountInString(d.Name) > MaxDimensionName:
		return bad("name must be 1-%d characters", MaxDimensionName)
	case !PropKeyRe.MatchString(d.Key):
		return bad("key must be 1-64 letters, digits, _ . or -")
	case d.Scope != ScopeVisit && d.Scope != ScopeAction:
		return bad("scope must be visit or action")
	case utf8.RuneCountInString(d.Description) > MaxDimensionDescription:
		return bad("description must be at most %d characters", MaxDimensionDescription)
	}
	return nil
}

// DefaultSearchParams are the query parameters that mark a pageview as a site search on a new site.
var DefaultSearchParams = []string{"q", "query", "s", "search", "keyword"}

// NormalizeSearchParams trims, lower-cases and de-duplicates site search parameter names and checks them
// (at most MaxSearchParams names without spaces or & = # ?); errors wrap ErrInvalidSearchParams.
func NormalizeSearchParams(in []string) ([]string, error) {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slices.Contains(out, s) {
			continue
		}
		if len(s) > maxParamName || strings.ContainsAny(s, "&=#? \t") {
			return nil, fmt.Errorf("%w: %q is not a parameter name", ErrInvalidSearchParams, s)
		}
		out = append(out, s)
	}
	if len(out) > MaxSearchParams {
		return nil, fmt.Errorf("%w: at most %d parameters", ErrInvalidSearchParams, MaxSearchParams)
	}
	return out, nil
}

// ErrInvalidSearchParams wraps every NormalizeSearchParams error.
var ErrInvalidSearchParams = errors.New("invalid site search parameters")

// SearchKeyword returns the site search keyword of a page URL's query (raw, without "?"): the first non-empty value
// of one of params (Site.SearchParams: comma-separated lower-case names, compared case-insensitively), skipping names
// p strips, or "".
func SearchKeyword(query, params string, p Privacy) string {
	names := strings.Split(params, ",")
	for query != "" {
		var kv string
		kv, query, _ = strings.Cut(query, "&")
		name, value, _ := strings.Cut(kv, "=")
		if value == "" || !slices.Contains(names, strings.ToLower(name)) || p.StripsParam(name) {
			continue
		}
		if dec, err := url.QueryUnescape(value); err == nil {
			value = dec
		}
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}
