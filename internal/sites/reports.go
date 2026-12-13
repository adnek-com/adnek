package sites

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Saved reports and annotations. Both use the segment visibilities and Owner.

// Report and annotation limits (mirrored by CHECK constraints, migration 00020).
const (
	MaxReportName        = 100
	MaxReportDescription = 500
	MaxReportMetrics     = 10
	MaxReportDimensions  = 3
	MaxAnnotationNote    = 500
	MaxAnnotationDays    = 366
)

var (
	// ErrReportNotFound means the saved report does not exist in the org or the caller cannot see it.
	ErrReportNotFound = errors.New("report not found")
	// ErrInvalidReport wraps every CustomReport.Validate error.
	ErrInvalidReport = errors.New("invalid report")
	// ErrAnnotationNotFound means the annotation does not exist in the org or the caller cannot see it.
	ErrAnnotationNotFound = errors.New("annotation not found")
	// ErrInvalidAnnotation wraps every Annotation.Validate error.
	ErrInvalidAnnotation = errors.New("invalid annotation")
	// ErrInvalidRollup means a group's (kind group) members are not 2-100 websites and apps of its org.
	ErrInvalidRollup = errors.New("invalid group")
)

// Group (kind group) member limits (the semantic layer queries at most 100 sites at once).
const (
	MinRollupSites = 2
	MaxRollupSites = 100
)

// ReportPeriods are the rolling presets a saved report may pin (SharePeriod); empty = the viewer's current range.
var ReportPeriods = []string{"today", "7d", "30d", "90d", "month", "last-month", "12m"}

// ReportDefinition is what a saved Explorer report shows: a semantic query without sites and dates, plus its chart.
// Metric, dimension and filter ids are checked against the catalog by the API.
type ReportDefinition struct {
	Metrics    []string `json:"metrics" minItems:"1" maxItems:"10" nullable:"false" doc:"Metric ids from the catalog (1-10); the first drives the chart and the default sort."`
	Dimensions []string `json:"dimensions,omitempty" maxItems:"3" doc:"Dimension ids to group by (0-3)."`
	Interval   string   `json:"interval,omitempty" enum:"hour,day,week,month" doc:"Time bucket: a time series instead of (or in addition to) dimensions."`
	Filter     string   `json:"filter,omitempty" maxLength:"4000" doc:"Filter in the Matomo segment syntax (the web UI's f parameter)."`
	SortField  string   `json:"sort_field,omitempty" maxLength:"100" doc:"A selected metric or dimension id, or date; default: the first metric (date with an interval)."`
	SortDesc   bool     `json:"sort_desc,omitempty"`
	Limit      int      `json:"limit,omitempty" minimum:"0" maximum:"1000" doc:"Rows, default 50."`
	Chart      string   `json:"chart,omitempty" enum:"auto,table,bar,line,heatmap" doc:"auto: line with an interval, heatmap for two bucketed dimensions, else bars."`
	Period     string   `json:"period,omitempty" enum:"today,7d,30d,90d,month,last-month,12m" doc:"Pinned rolling period; empty = the range the viewer has selected."`
	Compare    bool     `json:"compare,omitempty" doc:"Show the previous period next to the current one."`
}

// CustomReport is a saved Explorer report of a site (a roll-up site reports on its members).
type CustomReport struct {
	ID          int64            `json:"id"`
	OrgID       uint32           `json:"-"`
	SiteID      uint32           `json:"site_id"`
	Name        string           `json:"name" doc:"Display name (1-100 characters)."`
	Description string           `json:"description" doc:"Optional note (max 500 characters)."`
	Definition  ReportDefinition `json:"definition"`
	Visibility  string           `json:"visibility" enum:"private,org" doc:"private: only the creator sees it; org: everyone who can read the site."`
	Owner       Owner            `json:"-"`
	CreatedAt   time.Time        `json:"created_at"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

func badReport(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidReport, fmt.Sprintf(format, a...))
}

// Validate trims Name and Description in place and checks the stored fields.
func (r *CustomReport) Validate() error {
	r.Name, r.Description = strings.TrimSpace(r.Name), strings.TrimSpace(r.Description)
	d := &r.Definition
	switch {
	case r.Name == "" || utf8.RuneCountInString(r.Name) > MaxReportName:
		return badReport("name must be 1-%d characters", MaxReportName)
	case utf8.RuneCountInString(r.Description) > MaxReportDescription:
		return badReport("description must be at most %d characters", MaxReportDescription)
	case r.Visibility != SegmentPrivate && r.Visibility != SegmentOrg:
		return badReport("visibility must be private or org")
	case len(d.Metrics) == 0 || len(d.Metrics) > MaxReportMetrics:
		return badReport("definition needs 1-%d metrics", MaxReportMetrics)
	case len(d.Dimensions) > MaxReportDimensions:
		return badReport("definition takes at most %d dimensions", MaxReportDimensions)
	case d.Interval != "" && !slices.Contains([]string{"hour", "day", "week", "month"}, d.Interval):
		return badReport("interval must be hour, day, week or month")
	case d.Period != "" && !slices.Contains(ReportPeriods, d.Period):
		return badReport("period must be one of %s", strings.Join(ReportPeriods, ", "))
	case d.Chart != "" && !slices.Contains([]string{"auto", "table", "bar", "line", "heatmap"}, d.Chart):
		return badReport("chart must be auto, table, bar, line or heatmap")
	case d.Limit < 0 || d.Limit > 1000:
		return badReport("limit must be 0-1000")
	case utf8.RuneCountInString(d.Filter) > MaxSegmentFilter:
		return badReport("filter must be at most %d characters", MaxSegmentFilter)
	}
	return nil
}

// OwnedBy reports whether o created the report.
func (r CustomReport) OwnedBy(o Owner) bool { return ownedBy(r.Owner, o) }

// Annotation is a dated note on a site's charts (a deploy, a campaign, an outage).
type Annotation struct {
	ID         int64     `json:"id"`
	OrgID      uint32    `json:"-"`
	SiteID     uint32    `json:"site_id"`
	Day        string    `json:"day" doc:"The day (YYYY-MM-DD, site time zone) the note marks; the first day of a range."`
	EndDay     string    `json:"end_day,omitempty" doc:"Last day of a range (inclusive); absent for a single day."`
	Note       string    `json:"note" doc:"The note (1-500 characters)."`
	Visibility string    `json:"visibility" enum:"private,org" doc:"private: only the creator sees it; org: everyone who can read the site."`
	Author     string    `json:"author" doc:"Name (or email) of the user or service account that created it; empty if deleted."`
	Owner      Owner     `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// Validate trims Note in place and checks the stored fields.
func (a *Annotation) Validate() error {
	a.Note = strings.TrimSpace(a.Note)
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidAnnotation, fmt.Sprintf(format, args...))
	}
	day, err := time.Parse(time.DateOnly, a.Day)
	if err != nil {
		return bad("day must be YYYY-MM-DD")
	}
	if a.EndDay == a.Day {
		a.EndDay = ""
	}
	if a.EndDay != "" {
		end, err := time.Parse(time.DateOnly, a.EndDay)
		if err != nil || end.Before(day) || end.Sub(day) >= MaxAnnotationDays*24*time.Hour {
			return bad("end_day must be YYYY-MM-DD, on or after day and within %d days of it", MaxAnnotationDays)
		}
	}
	switch {
	case a.Note == "" || utf8.RuneCountInString(a.Note) > MaxAnnotationNote:
		return bad("note must be 1-%d characters", MaxAnnotationNote)
	case a.Visibility != SegmentPrivate && a.Visibility != SegmentOrg:
		return bad("visibility must be private or org")
	}
	return nil
}

// OwnedBy reports whether o created the annotation.
func (a Annotation) OwnedBy(o Owner) bool { return ownedBy(a.Owner, o) }

func ownedBy(owner, o Owner) bool {
	return (o.UserID != 0 && owner.UserID == o.UserID) || (o.ServiceAccountID != 0 && owner.ServiceAccountID == o.ServiceAccountID)
}
