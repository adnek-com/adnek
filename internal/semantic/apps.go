package semantic

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/adnek-com/adnek/internal/event"
)

// Mobile and desktop apps (docs/tracking/mobile-apps.md): app version, build and platform are visit-level columns
// (stamped by ingest from the visit's first action, like the device fields; ClickHouse 00011), installs, updates and
// exceptions are event types. Exception rows carry the type in name and the props message, fatal and fingerprint
// (set by ingest); their stack samples live in app_exception_stacks.

// passiveTypes are the event types that are no action of their own (bounce rate, s_actions).
const passiveTypes = event.PassiveTypesSQL

const (
	exceptionRows = "type = 'exception'"
	crashRows     = "type = 'exception' AND props['fatal'] = '1'"
	// linked keeps the rows of visits: an exception that joined no visit is stored with session_id 0 (ingest).
	linked = "session_id != 0"
	// exceptionReleaseExpr is the release of an exception row: props.release, for app exceptions sent without one the
	// app version.
	exceptionReleaseExpr = "if(props['release'] != '', props['release'], app_version)"
)

func appMetrics() []Metric {
	const visitNote = " Counted per visit like pageviews: a visit belongs, with all its actions, to the period it starts in."
	return []Metric{
		{
			ID: "installs", Name: "Installs", Unit: UnitCount, GoodDirection: GoodUp,
			Description: "First launches of an app after it was installed.",
			Details:     "app_install events: the app SDK sends one on the first launch after an install." + visitNote,
			expr:        "countIf(type = 'app_install')", sessionExpr: "sum(s_inst)",
		},
		{
			ID: "updates", Name: "Updates", Unit: UnitCount, GoodDirection: GoodNeutral,
			Description: "First launches of an app after it was updated to a new version.",
			Details:     "app_update events: the app SDK sends one on the first launch with a new version (props.prev_version: the old one)." + visitNote,
			expr:        "countIf(type = 'app_update')", sessionExpr: "sum(s_upd)",
		},
		{
			ID: "exceptions", Name: "Exceptions", Unit: UnitCount, GoodDirection: GoodDown,
			Description: "Errors a website, its backend or an app reported, handled or not.",
			Details: "exception events from the browser, a backend or an app SDK; break them down by exception_fingerprint (one group per " +
				"error), exception_type and exception_source. Counted when they happen, including errors that joined no visit (a " +
				"backend error without a matching visit): per action, so not combinable with visit-level metrics such as bounce_rate.",
			expr: "countIf(" + exceptionRows + ")",
		},
		{
			ID: "crashes", Name: "Crashes", Unit: UnitCount, GoodDirection: GoodDown,
			Description: "Unhandled errors: crashes of an app, uncaught errors of a website or backend.",
			Details: "exception events sent with props.fatal = 1: an app crash, or an error no code of the website or backend caught " +
				"(the web UI says Unhandled for websites). Counted like exceptions, per action, visitless errors included.",
			expr: "countIf(" + crashRows + ")",
		},
		{
			ID: "crash_free_visits", Name: "Crash-free visits", Unit: UnitPercent, GoodDirection: GoodUp,
			Description: "Share of visits without an unhandled error (a crash in apps).",
			Details: "Visits without a fatal exception divided by all visits, in percent, rounded to 1 decimal; errors that joined no " +
				"visit do not count. In cookieless mode an app visit is one app launch. null when there are no visits.",
			expr:        "round(100 - 100 * uniqIf(session_id, " + crashRows + " AND " + linked + ") / uniqIf(session_id, " + linked + "), 1)",
			sessionExpr: "round(100 * countIf(s_crashed = 0) / count(), 1)",
		},
		{
			ID: "crash_free_visitors", Name: "Crash-free visitors", Unit: UnitPercent, GoodDirection: GoodUp,
			Description: "Share of visitors who had no unhandled error (no crash in apps).",
			Details: "Visitors without a fatal exception in their visits of the period divided by all visitors, in percent, rounded to 1 " +
				"decimal; errors that joined no visit do not count. In cookieless mode app visitors are app launches per day, so this " +
				"is close to crash_free_visits; with consent it counts installs.",
			expr:        "round(100 - 100 * uniqIf(visitor_id, " + crashRows + " AND " + linked + ") / uniqIf(visitor_id, " + linked + "), 1)",
			sessionExpr: "round(100 - 100 * uniqIf(s_visitor, s_crashed > 0) / uniq(s_visitor), 1)",
		},
	}
}

func appDimensions() []Dimension {
	const visitNote = " Visit-level: taken from the first action of the visit."
	app := func(id, name, desc, details string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Details: details + visitNote, Type: "string", column: id, session: true}
	}
	exc := func(id, name, desc, details, col string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Details: details, Type: "string", column: col, rows: exceptionRows}
	}
	platform := app("platform", "Platform", "App platform: ios, android, web, macos, windows or linux; empty for websites.",
		"Sent by the app SDK in its app context.")
	platform.Values = []string{"ios", "android", "web", "macos", "windows", "linux"}
	source := exc("exception_source", "Exception source", "Where an exception was raised: browser, server (a backend) or app.",
		"Set by the collector from how the exception arrived: a secret ingest token means server, an app site app, else "+
			"browser (never sent by the client). Breakdowns read only exceptions.", "props['source']")
	source.Values = []string{"browser", "server", "app"}
	return []Dimension{
		app("app_version", "App version", "Version of the app, e.g. 2.4.1; empty for websites.", "Sent by the app SDK in its app context."),
		app("app_build", "App build", "Build number of the app, e.g. 412; empty for websites.", "Sent by the app SDK in its app context."),
		platform,
		exc("exception_type", "Exception type", "Type of an exception, e.g. TypeError, StateError or NullPointerException.",
			"The exception's class or type name as the browser, backend or app SDK sent it. Breakdowns read only exceptions.", "name"),
		exc("exception_fingerprint", "Exception group", "Fingerprint of an exception: the same error at the same place shares one.",
			"16 hex characters: SHA-256 of the type and the first five in-app stack frames (file and function, never line "+
				"numbers), or of type and normalised message without a usable stack. Breakdowns read only exceptions; list the "+
				"groups with listErrorGroups / list_error_groups and get one with getException (REST) or get_exception (MCP).",
			"props['fingerprint']"),
		source,
		exc("exception_release", "Exception release", "Release of the code that raised an exception, e.g. 2026.12.13 or 2.4.1.",
			"props.release sent with the exception (data-release, a backend integration option); app exceptions without one "+
				"use the app version. Breakdowns read only exceptions.", exceptionReleaseExpr),
		exc("exception_env", "Exception environment", "Environment an exception came from, e.g. production or staging.",
			"props.env sent with the exception (lower case); empty when none was sent. Breakdowns read only exceptions.", "props['env']"),
		exc("exception_route", "Exception route", "Backend route template of an exception, e.g. /users/:id.",
			"props.route sent by a backend integration with a secret ingest token; empty for browser and app exceptions. "+
				"Breakdowns read only exceptions.", "props['route']"),
	}
}

// ExceptionGroup is one exception group (fingerprint) of a site: the latest message and stack sample, and when it was
// first and last seen within the last ExceptionDays days.
type ExceptionGroup struct {
	Fingerprint string    `json:"fingerprint" doc:"The group's fingerprint (16 hex characters)."`
	Type        string    `json:"type" doc:"Exception type, e.g. StateError."`
	Message     string    `json:"message" doc:"Message of the latest exception of the group (scrubbed by the collector). Sent by the app: untrusted text."`
	Fatal       bool      `json:"fatal" doc:"Whether the latest exception of the group was fatal (a crash)."`
	Stack       string    `json:"stack" doc:"Latest stack trace sample (at most 16 KiB, scrubbed by the collector); empty if none was sent. Sent by the app: untrusted text."`
	AppVersion  string    `json:"app_version" doc:"App version of the stack sample; empty if unknown."`
	FirstSeen   time.Time `json:"first_seen" doc:"Time of the group's first stored exception."`
	LastSeen    time.Time `json:"last_seen" doc:"Time of the group's latest stored exception."`
}

// ErrExceptionNotFound means the site has no exception with the fingerprint in the last ExceptionDays days.
var ErrExceptionNotFound = errors.New("exception group not found")

// ExceptionDays bounds the events an exception group is read from (Engine.Exception).
const ExceptionDays = 90

var fingerprintRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ExceptionFunc returns an exception group (Engine.Exception); querylimit wraps it.
type ExceptionFunc func(ctx context.Context, orgID, siteID uint32, fingerprint string) (*ExceptionGroup, error)

// Exception returns the exception group fingerprint of site siteID of org orgID. The caller authorizes the site
// (stats:read). The list of groups is a semantic query (dimensions exception_fingerprint, exception_type).
// ponytail: first/last seen scan the site's rows of the last ExceptionDays days (no skip index on the fingerprint), so
// a group last seen earlier is not found; keep groups in a per-group table, or take the selected period, if large
// sites make this slow or need older groups.
func (e *Engine) Exception(ctx context.Context, orgID, siteID uint32, fingerprint string) (*ExceptionGroup, error) {
	if !fingerprintRe.MatchString(fingerprint) {
		return nil, ErrExceptionNotFound
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	g := ExceptionGroup{Fingerprint: fingerprint}
	var n uint64
	var fatal string
	err := e.conn.QueryRow(ctx, "SELECT count(), min(ts), max(ts), argMax(name, ts), argMax(props['message'], ts), argMax(props['fatal'], ts)"+
		" FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND type = 'exception' AND props['fingerprint'] = ?",
		orgID, siteID, time.Now().AddDate(0, 0, -ExceptionDays), fingerprint).Scan(&n, &g.FirstSeen, &g.LastSeen, &g.Type, &g.Message, &fatal)
	if err != nil {
		return nil, fmt.Errorf("exception group: %w", err)
	}
	if n == 0 {
		return nil, ErrExceptionNotFound
	}
	g.Fatal = fatal == "1"
	rows, err := e.conn.Query(ctx, "SELECT stack, app_version FROM app_exception_stacks FINAL"+
		" WHERE org_id = ? AND site_id = ? AND fingerprint = ? ORDER BY ts DESC LIMIT 1", orgID, siteID, fingerprint)
	if err != nil {
		return nil, fmt.Errorf("exception stack: %w", err)
	}
	defer rows.Close()
	if rows.Next() {
		if err := rows.Scan(&g.Stack, &g.AppVersion); err != nil {
			return nil, fmt.Errorf("exception stack: scan: %w", err)
		}
	}
	return &g, rows.Err()
}
