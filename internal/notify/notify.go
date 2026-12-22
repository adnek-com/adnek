// Package notify sends alerts and scheduled reports: threshold alerts
// on one site's metric, email reports over sites, delivered by email to org members and to Slack, Microsoft
// Teams and signed webhooks. Queries run through the semantic layer with an aggregate-only scope, so no
// visitor-level data reaches a message. One pod runs the schedule at a time (a Postgres advisory lock, like
// retention); deliveries go through an outbox table and are retried with backoff.
package notify

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Errors of the store and the service. API handlers map them to 404, 409 and 422.
var (
	ErrNotFound    = errors.New("not found")
	ErrExists      = errors.New("a channel with this name already exists")
	ErrInvalid     = errors.New("invalid")
	ErrUnavailable = errors.New("notification channels need ADNEK_SECRET_KEY")
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

// Alert periods, conditions and states.
const (
	PeriodHour = "hour"
	PeriodDay  = "day"
	PeriodWeek = "week"

	Above         = "above"
	Below         = "below"
	ChangePctUp   = "change_pct_up"
	ChangePctDown = "change_pct_down"
	// TrackingStopped holds while the site has received no event for Threshold hours (it never holds before the
	// first event). Metric, period and filter play no part.
	TrackingStopped = "tracking_stopped"
	// Unusual holds while the value leaves the range expected from the same period of the week in the last
	// BaselineWeeks weeks (expected): Threshold is the sensitivity k, MinChange the smallest difference that counts.
	Unusual = "unusual"
	// NewErrorGroup holds while exception groups appeared for the first time in the period, or resolved groups came back
	// in it (errors.go); ignored groups never count. It notifies for every period in which it holds. Metric and threshold
	// play no part; the filter must be empty.
	NewErrorGroup = "new_error_group"

	StateOK     = "ok"
	StateFiring = "firing"
)

// Report periods.
const (
	Daily   = "daily"
	Weekly  = "weekly"
	Monthly = "monthly"
)

// Channel kinds; KindEmail is a delivery kind only (members are not channels).
const (
	KindSlack   = "slack"
	KindTeams   = "teams"
	KindWebhook = "webhook"
	KindEmail   = "email"
)

// Delivery events and statuses.
const (
	EventFired    = "fired"
	EventResolved = "resolved"
	EventReport   = "report"
	EventTest     = "test"

	StatusPending = "pending"
	StatusSent    = "sent"
	StatusFailed  = "failed"
)

// Limits.
const (
	maxMembers  = 50
	maxChannels = 10
	maxSites    = 20
	maxSections = 10
	maxMetrics  = 8
	maxTopRows  = 50
)

// Targets are who an alert notifies: org members by email and notification channels.
type Targets struct {
	MemberIDs  []int64 `json:"member_ids" nullable:"false" maxItems:"50" doc:"User ids of org members to email (verified addresses only, checked at send time)."`
	ChannelIDs []int64 `json:"channel_ids" nullable:"false" maxItems:"10" doc:"Notification channel ids of the org."`
}

// AlertRule is what an alert watches.
type AlertRule struct {
	Metric    string  `json:"metric" minLength:"1" maxLength:"100" doc:"Metric id from the catalog, or a goal metric (conversions, goal:<id>:conversions, ...)."`
	Filter    string  `json:"filter" maxLength:"4000" doc:"Optional segment in the Matomo segment syntax (the web UI's f parameter); empty = all visits."`
	Period    string  `json:"period" enum:"hour,day,week" doc:"Evaluated period: the last complete hour, day or week (Monday-Sunday) in the site's time zone."`
	Condition string  `json:"condition" enum:"above,below,change_pct_up,change_pct_down,tracking_stopped,unusual,new_error_group" doc:"above/below compare the value with threshold; change_pct_up/down compare with the previous period (percent, or percentage points for percent metrics); tracking_stopped fires when the site has received no event for threshold hours (metric, period and filter play no part; filter must be empty); unusual fires when the value leaves the range expected from the same weekday (and hour) of the last baseline_weeks weeks; new_error_group sends, for every period in which they occur, the error groups first seen in it or back after being resolved (ignored groups never; metric and threshold play no part, filter must be empty)."`
	Threshold float64 `json:"threshold" doc:"Threshold value, or the change in percent (percentage points for percent metrics). tracking_stopped: hours without any event, 1-72. unusual: the sensitivity k, more than 0 and at most 10; the expected range is the median ± k × the scaled median absolute deviation (3 is a good start, higher fires less)."`
	// BaselineWeeks and MinChange belong to unusual only.
	BaselineWeeks int     `json:"baseline_weeks" required:"false" minimum:"0" maximum:"8" doc:"unusual: weeks of history the expected range is built from, 4-8; 0 means 6."`
	MinChange     float64 `json:"min_change" required:"false" minimum:"0" doc:"unusual: the smallest difference from the typical value that counts, in the metric's unit (keeps small websites from flapping); must be more than 0."`
}

// weeks returns the baseline weeks of an unusual rule (0 means defaultWeeks).
func (r AlertRule) weeks() int {
	if r.BaselineWeeks == 0 {
		return defaultWeeks
	}
	return r.BaselineWeeks
}

// defaultWeeks is the baseline of unusual alerts when none is set.
const defaultWeeks = 6

// Alert is a threshold alert on one site.
type Alert struct {
	ID     int64  `json:"id"`
	OrgID  uint32 `json:"org_id"`
	SiteID uint32 `json:"site_id"`
	Name   string `json:"name"`
	AlertRule
	Channels    Targets    `json:"channels"`
	Enabled     bool       `json:"enabled"`
	State       string     `json:"state" enum:"ok,firing" doc:"firing from the period the condition started to hold until it stops."`
	LastValue   *float64   `json:"last_value" doc:"Metric value of the last evaluated period; tracking_stopped: hours since the last event (null before the first event)."`
	LastPeriod  *time.Time `json:"last_period" doc:"Start of the last evaluated period."`
	LastFiredAt *time.Time `json:"last_fired_at"`
	CreatedBy   int64      `json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// Section is one block of a scheduled report: key figures or a top list, both semantic queries.
type Section struct {
	Kind      string   `json:"kind" enum:"kpis,top" doc:"kpis: key figures with the change vs the previous period; top: the top rows of a dimension."`
	Title     string   `json:"title,omitempty" maxLength:"100" doc:"Heading; default from the catalog."`
	Metrics   []string `json:"metrics" nullable:"false" minItems:"1" maxItems:"8" doc:"Metric ids; a top list sorts by the first."`
	Dimension string   `json:"dimension,omitempty" doc:"top: the dimension id (aggregate dimensions only)."`
	Limit     int      `json:"limit,omitempty" minimum:"0" maximum:"50" doc:"top: rows, default 10."`
}

// ReportFields are the writable fields of a scheduled report.
type ReportFields struct {
	Name      string    `json:"name" minLength:"1" maxLength:"100"`
	SiteIDs   []uint32  `json:"site_ids" nullable:"false" minItems:"1" maxItems:"20" doc:"Sites of the organization in the report."`
	Sections  []Section `json:"sections" nullable:"false" minItems:"1" maxItems:"10"`
	Period    string    `json:"period" enum:"daily,weekly,monthly" doc:"daily: yesterday; weekly: Monday-Sunday, sent on Monday; monthly: the previous calendar month, sent on the 1st."`
	SendHour  int       `json:"send_hour" minimum:"0" maximum:"23" doc:"Local hour (in timezone) the report is sent at."`
	Timezone  string    `json:"timezone" minLength:"1" maxLength:"64" doc:"IANA time zone of the periods and the send hour."`
	CSV       bool      `json:"csv" doc:"Attach one CSV file per section and site."`
	PDF       bool      `json:"pdf" required:"false" doc:"Default false. Attach one PDF with every site and section and a trend chart of the first key figure per site."`
	MemberIDs []int64   `json:"member_ids" nullable:"false" minItems:"1" maxItems:"50" doc:"Recipients: user ids of org members with a verified email who can read every site of the report (checked at send time)."`
	Enabled   bool      `json:"enabled"`
}

// Report is a scheduled email report.
type Report struct {
	ID    int64  `json:"id"`
	OrgID uint32 `json:"org_id"`
	ReportFields
	LastPeriod *time.Time `json:"last_period" doc:"Start of the last period sent."`
	LastSentAt *time.Time `json:"last_sent_at"`
	CreatedBy  int64      `json:"-"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
}

// Channel is a notification channel. URL and Secret are plaintext in memory only; the store keeps them sealed.
type Channel struct {
	ID       int64  `json:"id"`
	OrgID    uint32 `json:"org_id"`
	Name     string `json:"name"`
	Kind     string `json:"kind" enum:"slack,teams,webhook"`
	Host     string `json:"host" doc:"Host of the URL; the URL itself is stored encrypted and never shown again."`
	Language string `json:"language" enum:"en,de" doc:"Language of the channel's messages (members get emails in their own account language)."`
	// VerifiedAt: a person sent a successful test to the channel from the web UI (cleared when the URL changes). MCP
	// clients may only send to verified channels.
	VerifiedAt   *time.Time `json:"verified_at" doc:"When a person last sent a successful test to the channel from the web UI; null: not verified (changing the URL clears it). AI clients (MCP) may only send to verified channels."`
	URLSealed    []byte     `json:"-"`
	SecretSealed []byte     `json:"-"`
	CreatedBy    int64      `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// Delivery is one message to one target: the delivery log and the outbox.
type Delivery struct {
	ID            int64      `json:"id"`
	OrgID         uint32     `json:"org_id"`
	AlertID       *int64     `json:"alert_id"`
	ReportID      *int64     `json:"report_id"`
	ChannelID     *int64     `json:"channel_id"`
	WebhookID     *int64     `json:"webhook_id" doc:"Event webhook of the delivery (goal reached, order, refund, error group)."`
	Event         string     `json:"event" enum:"fired,resolved,report,test,goal,order,refund,error_group"`
	Kind          string     `json:"kind" enum:"email,slack,teams,webhook"`
	Target        string     `json:"target" doc:"Recipient email or channel name."`
	Status        string     `json:"status" enum:"pending,sent,failed"`
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"next_attempt_at"`
	Error         string     `json:"error"`
	Payload       []byte     `json:"-"`
	// IdempotencyKey identifies the event of an event webhook delivery: one row per (webhook, key).
	IdempotencyKey string     `json:"-"`
	CreatedAt      time.Time  `json:"created_at"`
	SentAt         *time.Time `json:"sent_at"`
}

// DeliveryFilter selects delivery log rows of an org.
type DeliveryFilter struct {
	OrgID     uint32
	AlertID   int64 // 0 = any
	ReportID  int64 // 0 = any
	WebhookID int64 // 0 = any
	Limit     int
}

// AlertEvaluation is the outcome of one evaluated period, stored together with its deliveries.
type AlertEvaluation struct {
	OrgID       uint32
	ID          int64
	State       string
	Value       *float64
	Period      time.Time
	LastFiredAt *time.Time
}

// Store is the Postgres side. Every method is scoped by org, except the job's cross-org scans.
type Store interface {
	TryAdvisoryLock(ctx context.Context, key int64) (unlock func(), ok bool, err error)

	ListChannels(ctx context.Context, orgID uint32) ([]Channel, error)
	GetChannel(ctx context.Context, orgID uint32, id int64) (Channel, error)
	CreateChannel(ctx context.Context, c Channel) (Channel, error)
	UpdateChannel(ctx context.Context, c Channel) (Channel, error)
	// VerifyChannel sets only verified_at, and only while the channel's sealed URL is still urlSealed (the tested one).
	VerifyChannel(ctx context.Context, orgID uint32, id int64, urlSealed []byte, at time.Time) (bool, error)
	DeleteChannel(ctx context.Context, orgID uint32, id int64) error

	ListAlerts(ctx context.Context, orgID, siteID uint32) ([]Alert, error)
	GetAlert(ctx context.Context, orgID uint32, id int64) (Alert, error)
	CreateAlert(ctx context.Context, a Alert) (Alert, error)
	UpdateAlert(ctx context.Context, a Alert) (Alert, error) // also writes State, LastValue, LastPeriod
	DeleteAlert(ctx context.Context, orgID uint32, id int64) error
	EnabledAlerts(ctx context.Context) ([]Alert, error)
	// RecordAlert stores an evaluation and its deliveries in one transaction.
	RecordAlert(ctx context.Context, e AlertEvaluation, ds []Delivery) error

	ListReports(ctx context.Context, orgID uint32) ([]Report, error)
	GetReport(ctx context.Context, orgID uint32, id int64) (Report, error)
	CreateReport(ctx context.Context, r Report) (Report, error)
	UpdateReport(ctx context.Context, r Report) (Report, error)
	DeleteReport(ctx context.Context, orgID uint32, id int64) error
	EnabledReports(ctx context.Context) ([]Report, error)
	// RecordReport marks period as sent and stores its deliveries in one transaction.
	RecordReport(ctx context.Context, orgID uint32, id int64, period, at time.Time, ds []Delivery) error

	// InsertDeliveries stores deliveries (pending ones are sent by the job; final ones are log rows).
	InsertDeliveries(ctx context.Context, ds []Delivery) error
	// PendingDeliveries returns due rows without their payload, which DeliveryPayload loads per send (a report's
	// attachments are on every recipient's row).
	PendingDeliveries(ctx context.Context, now time.Time, limit int) ([]Delivery, error)
	DeliveryPayload(ctx context.Context, orgID uint32, id int64) ([]byte, error)
	// FinishDelivery writes status, attempts, next attempt, error and sent time; final rows drop the payload.
	FinishDelivery(ctx context.Context, d Delivery) error
	ListDeliveries(ctx context.Context, f DeliveryFilter) ([]Delivery, error)
	PruneDeliveries(ctx context.Context, before time.Time) (int64, error)
	// ChannelUsage counts the alerts that post to each channel of the org.
	ChannelUsage(ctx context.Context, orgID uint32) (map[int64]int, error)
}

// SiteSource resolves sites (the org comes from the site).
type SiteSource interface {
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error)
}

// GroupSource resolves the groups among ids to their member sites (Postgres).
type GroupSource interface {
	GroupsByIDs(ctx context.Context, ids []uint32) (map[uint32][]uint32, error)
}

// UserSource loads recipients and their grants (iam.Store).
type UserSource interface {
	UserByID(ctx context.Context, id int64) (iam.User, error)
	UserGrants(ctx context.Context, userID int64) (authz.Grants, map[uint32]authz.OrgPolicy, error)
}

// GoalSource names goal metrics in messages.
type GoalSource interface {
	ListGoalsByOrg(ctx context.Context, orgID uint32) ([]sites.Goal, error)
}

// NameSource resolves org names.
type NameSource interface {
	OrgName(ctx context.Context, orgID uint32) (string, error)
}

// Runner runs semantic queries (querylimit.Runner around semantic.Engine).
type Runner interface {
	Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error)
}

// The sealed columns of a channel, bound to its org (iam.SealedIn).
const (
	urlColumn    = "notification_channels.url_sealed"
	secretColumn = "notification_channels.secret_sealed"
)

// Sealer encrypts channel URLs and secrets at rest (iam.Sealer).
type Sealer interface {
	Seal(plaintext []byte, binding string) ([]byte, error)
	Open(sealed []byte, binding string) ([]byte, error)
}

// ValidateRule checks an alert rule against the catalog: a known metric, a parsable aggregate-only filter.
func ValidateRule(cat *semantic.Catalog, r AlertRule) error {
	if !slices.Contains([]string{PeriodHour, PeriodDay, PeriodWeek}, r.Period) {
		return invalid("period must be hour, day or week")
	}
	if !slices.Contains([]string{Above, Below, ChangePctUp, ChangePctDown, TrackingStopped, Unusual, NewErrorGroup}, r.Condition) {
		return invalid("unknown condition %q", r.Condition)
	}
	switch r.Condition {
	case ChangePctUp, ChangePctDown:
		if r.Threshold <= 0 {
			return invalid("a change threshold must be more than 0")
		}
	case TrackingStopped:
		if r.Threshold < 1 || r.Threshold > 72 || r.Threshold != math.Trunc(r.Threshold) {
			return invalid("hours without events must be a whole number from 1 to 72")
		}
		if strings.TrimSpace(r.Filter) != "" {
			return invalid("tracking stopped watches the whole website or app: leave the filter empty")
		}
	case NewErrorGroup:
		if strings.TrimSpace(r.Filter) != "" {
			return invalid("new error groups watch the whole website or app: leave the filter empty")
		}
	case Unusual:
		if r.Threshold <= 0 || r.Threshold > 10 {
			return invalid("the sensitivity must be more than 0 and at most 10")
		}
		if r.BaselineWeeks != 0 && (r.BaselineWeeks < 4 || r.BaselineWeeks > 8) {
			return invalid("baseline_weeks must be 4 to 8")
		}
		if !(r.MinChange > 0) || math.IsInf(r.MinChange, 0) {
			return invalid("set a minimum change of more than 0")
		}
	}
	if _, err := Filters(cat, r.Filter); err != nil {
		return err
	}
	return checkMetrics(cat, []string{r.Metric})
}

// Filters parses an alert filter (segment syntax) into query filters; visitor-level dimensions are refused.
func Filters(cat *semantic.Catalog, filter string) ([]semantic.Filter, error) {
	fs, err := cat.ParseSegment(filter)
	if err != nil {
		return nil, invalid("filter: %s", strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
	}
	if cat.VisitorLevel(semantic.Query{Filters: fs}) {
		return nil, invalid("filter: visitor-level dimensions cannot be used in notifications")
	}
	return fs, nil
}

// goalMetricRe matches per-goal metric ids.
var goalMetricRe = regexp.MustCompile(`^goal:[1-9][0-9]{0,17}:(conversions|conversion_rate|revenue)$`)

// probe replaces per-goal metric ids by the all-goals conversions metric: the probe compiles without the org's
// goals. ponytail: a deleted goal id is caught at evaluation time (logged, failed preview), not on save.
func probe(metrics []string) []string {
	out := make([]string, len(metrics))
	for i, m := range metrics {
		out[i] = m
		if goalMetricRe.MatchString(m) {
			out[i] = "conversions"
		}
	}
	return out
}

// checkMetrics compiles a probe query: unknown metrics fail exactly as they would at send time.
func checkMetrics(cat *semantic.Catalog, metrics []string) error {
	if len(metrics) == 0 {
		return invalid("choose a metric")
	}
	_, _, err := cat.Compile(1, semantic.Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01", Metrics: probe(metrics)})
	if err != nil {
		return invalid("%s", strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
	}
	return nil
}

// ValidateTargets checks counts and that at least one target is set.
func ValidateTargets(t Targets) error {
	switch {
	case len(t.MemberIDs)+len(t.ChannelIDs) == 0:
		return invalid("choose at least one member or channel to notify")
	case len(t.MemberIDs) > maxMembers:
		return invalid("at most %d members", maxMembers)
	case len(t.ChannelIDs) > maxChannels:
		return invalid("at most %d channels", maxChannels)
	}
	return nil
}

// ValidateReport checks a report's schedule and sections against the catalog.
func ValidateReport(cat *semantic.Catalog, r ReportFields) error {
	if strings.TrimSpace(r.Name) == "" {
		return invalid("enter a name")
	}
	if strings.ContainsAny(r.Name, "\r\n") { // it is the e-mail subject
		return invalid("the name must be one line")
	}
	if len(r.SiteIDs) == 0 || len(r.SiteIDs) > maxSites {
		return invalid("choose 1 to %d sites", maxSites)
	}
	if len(r.MemberIDs) == 0 || len(r.MemberIDs) > maxMembers {
		return invalid("choose 1 to %d recipients", maxMembers)
	}
	if !slices.Contains([]string{Daily, Weekly, Monthly}, r.Period) {
		return invalid("period must be daily, weekly or monthly")
	}
	if r.SendHour < 0 || r.SendHour > 23 {
		return invalid("send_hour must be 0-23")
	}
	if _, err := location(r.Timezone); err != nil {
		return err
	}
	if len(r.Sections) == 0 || len(r.Sections) > maxSections {
		return invalid("add 1 to %d sections", maxSections)
	}
	for i, s := range r.Sections {
		if err := validateSection(cat, s); err != nil {
			return fmt.Errorf("section %d: %w", i+1, err)
		}
	}
	return nil
}

func validateSection(cat *semantic.Catalog, s Section) error {
	if len(s.Metrics) == 0 || len(s.Metrics) > maxMetrics {
		return invalid("choose 1 to %d metrics", maxMetrics)
	}
	switch s.Kind {
	case "kpis":
		if s.Dimension != "" {
			return invalid("key figures take no dimension")
		}
	case "top":
		if s.Limit < 0 || s.Limit > maxTopRows {
			return invalid("limit must be 1-%d", maxTopRows)
		}
		d, ok := dimension(cat, s.Dimension)
		if !ok {
			return invalid("unknown dimension %q", s.Dimension)
		}
		if d.Sensitivity == semantic.SensitivityVisitor {
			return invalid("visitor-level dimensions cannot be used in reports")
		}
		_, _, err := cat.Compile(1, semantic.Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-01",
			Metrics: probe(s.Metrics), Dimensions: []string{s.Dimension}})
		if err != nil {
			return invalid("%s", strings.TrimPrefix(err.Error(), semantic.ErrInvalidQuery.Error()+": "))
		}
		return nil
	default:
		return invalid("unknown section kind %q", s.Kind)
	}
	return checkMetrics(cat, s.Metrics)
}

func dimension(cat *semantic.Catalog, id string) (semantic.Dimension, bool) {
	i := slices.IndexFunc(cat.Dimensions(), func(d semantic.Dimension) bool { return d.ID == id })
	if i < 0 {
		return semantic.Dimension{}, false
	}
	return cat.Dimensions()[i], true
}

// location loads an IANA zone ("" and "Local" are refused: periods must not depend on the server).
func location(tz string) (*time.Location, error) {
	if tz == "" || tz == "Local" {
		return nil, invalid("unknown time zone %q", tz)
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, invalid("unknown time zone %q", tz)
	}
	return loc, nil
}

// ValidateChannelURL checks a channel URL: https with a host, no userinfo or fragment. Reachability (public
// address) is checked when sending, on the dialed address.
func ValidateChannelURL(raw string) (host string, err error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
		return "", invalid("use an https:// URL")
	}
	if len(raw) > 2048 {
		return "", invalid("the URL is too long")
	}
	return u.Hostname(), nil
}

// validEmail reports whether e is a bare address (recipients come from verified accounts; this guards headers).
func validEmail(e string) bool {
	a, err := mail.ParseAddress(e)
	return err == nil && a.Address == e && !strings.ContainsAny(e, "\r\n")
}
