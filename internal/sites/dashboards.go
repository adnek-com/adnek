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

// Dashboard limits.
const (
	GridColumns         = 12
	MaxWidgetHeight     = 12
	MaxWidgets          = 30
	MaxDashboardName    = 100
	MaxWidgetTitle      = 100
	MaxWidgetText       = 4000
	MaxShareFilter      = 4000
	MaxEmbedOrigins     = 10
	maxWidgetY          = 1000
	maxKPIMetrics       = 6
	maxBreakdownMetrics = 3
)

// Widget types.
const (
	WidgetKPI        = "kpi"
	WidgetTimeseries = "timeseries"
	WidgetBreakdown  = "breakdown"
	WidgetMap        = "map"
	WidgetGoals      = "goals"
	WidgetRealtime   = "realtime"
	WidgetText       = "text"
)

// Share period presets (rolling, resolved in the site time zone) and "custom" (fixed From/To).
var SharePeriods = []string{"today", "7d", "30d", "90d", "month", "last-month", "12m", "custom"}

var (
	// ErrDashboardNotFound means the dashboard (or share) does not exist in the org or the caller cannot see it.
	ErrDashboardNotFound = errors.New("dashboard not found")
	// ErrInvalidDashboard wraps every Dashboard/Widget/DashboardShare validation error.
	ErrInvalidDashboard = errors.New("invalid dashboard")

	widgetIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	geoRe      = regexp.MustCompile(`^(world|europe|[A-Z]{2})$`)
	// originRe: scheme://host[:port], host optionally starting with "*." (CSP host-source). Nothing else may reach
	// the frame-ancestors header.
	originRe = regexp.MustCompile(`^https?://(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*(:[0-9]{1,5})?$`)
)

// Widget is one typed semantic-query widget on the 12-column grid. Data widgets only choose what to measure;
// the dashboard's period, comparison and filters apply to all of them.
type Widget struct {
	ID        string   `json:"id" pattern:"^[A-Za-z0-9_-]{1,32}$" doc:"Widget id, unique in the dashboard (client generated)."`
	Type      string   `json:"type" enum:"kpi,timeseries,breakdown,map,goals,realtime,text" doc:"kpi: metric values with deltas; timeseries: one metric over time; breakdown: top values of a dimension; map: a metric by country or region; goals: conversions per goal; realtime: visitors in the last 5 minutes; text: a Markdown note."`
	X         int      `json:"x" minimum:"0" maximum:"11" doc:"Column (0-11)."`
	Y         int      `json:"y" minimum:"0" maximum:"1000" doc:"Row (grid units of 72 px)."`
	W         int      `json:"w" minimum:"1" maximum:"12" doc:"Width in columns; x + w <= 12."`
	H         int      `json:"h" minimum:"1" maximum:"12" doc:"Height in rows."`
	Title     string   `json:"title,omitempty" maxLength:"100" doc:"Card title; empty = the type's default."`
	Metrics   []string `json:"metrics,omitempty" maxItems:"6" doc:"Metric ids from the catalog: kpi 1-6, breakdown 1-3, timeseries and map exactly 1."`
	Dimension string   `json:"dimension,omitempty" maxLength:"64" doc:"breakdown: the dimension id to group by."`
	Limit     int      `json:"limit,omitempty" minimum:"0" maximum:"50" doc:"breakdown: rows (5-50, default 10); goals: goals (1-10, default 5)."`
	Interval  string   `json:"interval,omitempty" enum:"day,week,month" doc:"timeseries: time bucket, default day."`
	Geo       string   `json:"geo,omitempty" maxLength:"6" doc:"map: world (default), europe or an ISO country code (regions)."`
	Text      string   `json:"text,omitempty" maxLength:"4000" doc:"text: Markdown subset (headings, emphasis, code, lists, links). Never rendered as HTML."`
}

// Dashboard is a named grid of widgets owned by an org; SiteID nil = every site of the org.
type Dashboard struct {
	ID         int64     `json:"id"`
	OrgID      uint32    `json:"-"`
	SiteID     *uint32   `json:"site_id" doc:"The site the dashboard belongs to; null = every site of the organization (renders against the viewed site)."`
	Name       string    `json:"name" doc:"Display name (1-100 characters)."`
	Widgets    []Widget  `json:"widgets" nullable:"false"`
	Visibility string    `json:"visibility" enum:"private,org" doc:"private: only the creator sees it; org: everyone who can read the site."`
	Owner      Owner     `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// DashboardShare is a public read-only link to a dashboard with a frozen site, period, comparison and filter.
type DashboardShare struct {
	ID           int64      `json:"id"`
	OrgID        uint32     `json:"-"`
	DashboardID  int64      `json:"dashboard_id"`
	SiteID       uint32     `json:"site_id" doc:"The site the public page shows."`
	TokenHash    string     `json:"-"`
	Hint         string     `json:"hint" doc:"Last 4 characters of the token, to tell links apart."`
	Period       string     `json:"period" enum:"today,7d,30d,90d,month,last-month,12m,custom" doc:"Rolling preset resolved in the site time zone at view time, or custom (from/to)."`
	From         string     `json:"from,omitempty" doc:"custom: first day, YYYY-MM-DD."`
	To           string     `json:"to,omitempty" doc:"custom: last day, YYYY-MM-DD."`
	Compare      string     `json:"compare" enum:"previous,year,off"`
	Filter       string     `json:"filter" doc:"Frozen filter in the Matomo segment syntax; empty = none."`
	EmbedOrigins []string   `json:"embed_origins" nullable:"false" doc:"Origins that may embed the page in an iframe (frame-ancestors); empty = not embeddable."`
	Owner        Owner      `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    *time.Time `json:"expires_at" doc:"null = never."`
	RevokedAt    *time.Time `json:"-"`
	LastUsedAt   *time.Time `json:"last_used_at"`
}

func badDashboard(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidDashboard, fmt.Sprintf(format, a...))
}

// Validate trims Name and checks the dashboard and every widget (structure only; metric and dimension ids are
// checked against the catalog by the API).
func (d *Dashboard) Validate() error {
	d.Name = strings.TrimSpace(d.Name)
	switch {
	case d.Name == "" || utf8.RuneCountInString(d.Name) > MaxDashboardName:
		return badDashboard("name must be 1-%d characters", MaxDashboardName)
	case d.Visibility != SegmentPrivate && d.Visibility != SegmentOrg:
		return badDashboard("visibility must be private or org")
	case len(d.Widgets) > MaxWidgets:
		return badDashboard("at most %d widgets", MaxWidgets)
	}
	if d.Widgets == nil {
		d.Widgets = []Widget{}
	}
	seen := map[string]bool{}
	for i := range d.Widgets {
		w := &d.Widgets[i]
		if seen[w.ID] {
			return badDashboard("duplicate widget id %q", w.ID)
		}
		seen[w.ID] = true
		if err := w.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// Validate checks the grid position and the fields the widget's type needs, and fills type defaults.
func (w *Widget) Validate() error {
	w.Title = strings.TrimSpace(w.Title)
	switch {
	case !widgetIDRe.MatchString(w.ID):
		return badDashboard("widget id must be 1-32 letters, digits, - or _")
	case w.X < 0 || w.W < 1 || w.X+w.W > GridColumns || w.Y < 0 || w.Y > maxWidgetY || w.H < 1 || w.H > MaxWidgetHeight:
		return badDashboard("widget %s: position must fit the %d-column grid (1-%d rows high)", w.ID, GridColumns, MaxWidgetHeight)
	case utf8.RuneCountInString(w.Title) > MaxWidgetTitle:
		return badDashboard("widget %s: title must be at most %d characters", w.ID, MaxWidgetTitle)
	}
	n := len(w.Metrics)
	bad := func(what string) error { return badDashboard("widget %s (%s): %s", w.ID, w.Type, what) }
	switch w.Type {
	case WidgetKPI:
		if n < 1 || n > maxKPIMetrics {
			return bad(fmt.Sprintf("needs 1-%d metrics", maxKPIMetrics))
		}
	case WidgetTimeseries:
		if n != 1 {
			return bad("needs exactly 1 metric")
		}
		if w.Interval == "" {
			w.Interval = "day"
		}
		if !slices.Contains([]string{"day", "week", "month"}, w.Interval) {
			return bad("interval must be day, week or month")
		}
	case WidgetBreakdown:
		if n < 1 || n > maxBreakdownMetrics || w.Dimension == "" {
			return bad(fmt.Sprintf("needs a dimension and 1-%d metrics", maxBreakdownMetrics))
		}
		if w.Limit == 0 {
			w.Limit = 10
		}
		if w.Limit < 5 || w.Limit > 50 {
			return bad("limit must be 5-50")
		}
	case WidgetMap:
		if n != 1 {
			return bad("needs exactly 1 metric")
		}
		if w.Geo == "" {
			w.Geo = "world"
		}
		if !geoRe.MatchString(w.Geo) {
			return bad("geo must be world, europe or an ISO country code")
		}
	case WidgetGoals:
		if w.Limit == 0 {
			w.Limit = 5
		}
		if w.Limit < 1 || w.Limit > 10 {
			return bad("limit must be 1-10")
		}
	case WidgetRealtime:
	case WidgetText:
		if utf8.RuneCountInString(w.Text) > MaxWidgetText {
			return bad(fmt.Sprintf("text must be at most %d characters", MaxWidgetText))
		}
	default:
		return badDashboard("widget %s: unknown type %q", w.ID, w.Type)
	}
	return nil
}

// Validate checks the frozen options of a share link (the filter syntax is checked by the semantic layer).
func (s *DashboardShare) Validate() error {
	if !slices.Contains(SharePeriods, s.Period) {
		return badDashboard("period must be one of %s", strings.Join(SharePeriods, ", "))
	}
	if s.Period == "custom" {
		from, err1 := time.Parse(time.DateOnly, s.From)
		to, err2 := time.Parse(time.DateOnly, s.To)
		if err1 != nil || err2 != nil || to.Before(from) {
			return badDashboard("custom period needs from <= to (YYYY-MM-DD)")
		}
	} else {
		s.From, s.To = "", ""
	}
	if !slices.Contains([]string{"previous", "year", "off"}, s.Compare) {
		return badDashboard("compare must be previous, year or off")
	}
	if utf8.RuneCountInString(s.Filter) > MaxShareFilter {
		return badDashboard("filter must be at most %d characters", MaxShareFilter)
	}
	if len(s.EmbedOrigins) > MaxEmbedOrigins {
		return badDashboard("at most %d embed origins", MaxEmbedOrigins)
	}
	for i, o := range s.EmbedOrigins {
		o = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(o)), "/")
		u, err := url.Parse(strings.Replace(o, "*.", "x.", 1))
		if !originRe.MatchString(o) || err != nil || (u.Scheme == "http" && u.Hostname() != "localhost") {
			return badDashboard("embed origin %q must be https://host[:port] (or http://localhost), optionally https://*.host", s.EmbedOrigins[i])
		}
		s.EmbedOrigins[i] = o
	}
	if s.EmbedOrigins == nil {
		s.EmbedOrigins = []string{}
	}
	return nil
}

// OwnedBy reports whether o created the dashboard.
func (d Dashboard) OwnedBy(o Owner) bool {
	return (o.UserID != 0 && d.Owner.UserID == o.UserID) ||
		(o.ServiceAccountID != 0 && d.Owner.ServiceAccountID == o.ServiceAccountID)
}

// Active reports whether the link may be used at now (not revoked, not expired).
func (s DashboardShare) Active(now time.Time) bool {
	return s.RevokedAt == nil && (s.ExpiresAt == nil || now.Before(*s.ExpiresAt))
}

// Range is an inclusive day range (YYYY-MM-DD).
type Range struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// SharePeriod resolves a share's frozen period and comparison for today (a date in the site time zone); the
// presets match the web UI's (web/src/lib/calendar.ts). prev is nil when compare is off.
func SharePeriod(period, from, to, compare string, today time.Time) (cur Range, prev *Range) {
	day := func(t time.Time) string { return t.Format(time.DateOnly) }
	y, m, _ := today.Date()
	monthStart := time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	yesterday := today.AddDate(0, 0, -1)
	lastN := func(n int) Range { return Range{day(yesterday.AddDate(0, 0, -(n - 1))), day(yesterday)} }
	switch period {
	case "today":
		cur = Range{day(today), day(today)}
	case "7d":
		cur = lastN(7)
	case "90d":
		cur = lastN(90)
	case "month":
		cur = Range{day(monthStart), day(today)}
	case "last-month":
		cur = Range{day(monthStart.AddDate(0, -1, 0)), day(monthStart.AddDate(0, 0, -1))}
	case "12m":
		cur = Range{day(monthStart.AddDate(-1, 0, 0)), day(monthStart.AddDate(0, 0, -1))}
	case "custom":
		cur = Range{from, to}
	default: // "30d"
		cur = lastN(30)
	}
	f, _ := time.Parse(time.DateOnly, cur.From)
	t, _ := time.Parse(time.DateOnly, cur.To)
	switch compare {
	case "off":
		return cur, nil
	case "year":
		shift := func(d time.Time) string {
			if d.Month() == time.February && d.Day() == 29 {
				d = d.AddDate(0, 0, -1)
			}
			return day(d.AddDate(-1, 0, 0))
		}
		return cur, &Range{shift(f), shift(t)}
	}
	days := int(t.Sub(f).Hours()/24) + 1
	return cur, &Range{day(f.AddDate(0, 0, -days)), day(f.AddDate(0, 0, -1))}
}
