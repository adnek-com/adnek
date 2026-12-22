package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// windowArgs are the arguments other than from/to by which a tool reads days outside the window it is asked for.
var windowArgs = []string{"since", "lookback_days", "window_days", "history_days", "periods", "baseline_weeks"}

// rangeEngine refuses a query over its scope's longest period, as semantic.Engine does, and records the scopes of
// the analyses that enforce it themselves.
type rangeEngine struct {
	mu     sync.Mutex
	scopes []semantic.Scope
}

func (e *rangeEngine) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	for _, r := range [][2]string{{q.From, q.To}, {q.CompareFrom, q.CompareTo}} {
		from, err1 := time.Parse(time.DateOnly, r[0])
		to, err2 := time.Parse(time.DateOnly, r[1])
		if days := int(to.Sub(from).Hours()/24) + 1; err1 == nil && err2 == nil && s.MaxRangeDays > 0 && days > s.MaxRangeDays {
			return nil, fmt.Errorf("%w: %d days; at most %d days", semantic.ErrInvalidQuery, days, s.MaxRangeDays)
		}
	}
	return &semantic.Result{Columns: []semantic.Column{{ID: "visits", Kind: "metric", Type: "number"}}, Rows: [][]any{}}, nil
}

func (e *rangeEngine) record(s semantic.Scope) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scopes = append(e.scopes, s)
}

// argNames lists the JSON argument names of an input type, embedded structs included.
func argNames(t reflect.Type) []string {
	var out []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			out = append(out, argNames(f.Type)...)
			continue
		}
		out = append(out, name)
	}
	return out
}

// TestMaxRangeEveryTool (M2): every tool that takes a date range honours max_range_days. A from/to period over the
// limit is refused for every tool that has one; the tools that read days outside it (windowArgs) each have a case
// here: the days their result shows count (refused), baselines that only feed aggregates do not (allowed), fixed
// windows are clamped and say so, and analyses that enforce the limit themselves get it in their scope.
func TestMaxRangeEveryTool(t *testing.T) {
	eng := &rangeEngine{}
	o := fullOptions()
	o.Sites = fakeSites{1: {{ID: 1, OrgID: 1, Timezone: "UTC", Kind: sites.KindWebsite, VisitorLogEnabled: true}}}
	// The fixed lookbacks below read from the earliest time their context allows (semantic.WithSince), as semantic does.
	since := func(ctx context.Context, days int) time.Time {
		return cmp.Or(semantic.SinceOf(ctx), time.Now().UTC().AddDate(0, 0, -days))
	}
	o.Visits = sinceVisits{since: since}
	o.Exception = func(ctx context.Context, _, _ uint32, _ string) (*semantic.ExceptionGroup, error) {
		return &semantic.ExceptionGroup{FirstSeen: since(ctx, semantic.ExceptionDays)}, nil
	}
	o.ErrorGroups = func(ctx context.Context, _, _ uint32, _ semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
		return []semantic.ErrorGroup{{FirstSeen: since(ctx, semantic.ExceptionDays)}}, nil
	}
	o.Engine, o.Auth, o.State, o.Drops = eng, auth.New(restrictedVerifier{}, nil), fakeState{}, nil
	o.Goals, o.Funnels, o.Segments, o.Dashboards, o.Notify, o.Dimensions = nil, nil, nil, nil, nil, nil // config lists: none
	o.Attribution = func(context.Context, uint32, []uint32, semantic.AttributionQuery) (*semantic.Attribution, error) {
		return &semantic.Attribution{}, nil
	}
	o.Retention = func(_ context.Context, s semantic.Scope, _ semantic.RetentionQuery) (*semantic.RetentionResult, error) {
		eng.record(s)
		return &semantic.RetentionResult{}, nil
	}
	srv := httptest.NewServer(handler(o, false))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "month")
	day := func(back int) string { return time.Now().UTC().AddDate(0, 0, -back).Format(time.DateOnly) }

	cases := map[string]func(t *testing.T){
		"get_attribution": func(t *testing.T) {
			refused(t, cs, "get_attribution", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-07"}, "lookback_days")
			allowed(t, cs, "get_attribution", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-01"}) // 1 + 30 days
		},
		"get_journeys": func(t *testing.T) {
			refused(t, cs, "get_journeys", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-28"}, "window_days")
		},
		"get_retention": func(t *testing.T) {
			allowed(t, cs, "get_retention", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-07", "periods": 8})
			if s := eng.scopes[len(eng.scopes)-1]; s.MaxRangeDays != 31 { // semantic.Engine.Retention counts the periods
				t.Errorf("retention scope MaxRangeDays = %d", s.MaxRangeDays)
			}
		},
		"get_anomalies": func(t *testing.T) { // the weeks before each day are a baseline
			allowed(t, cs, "get_anomalies", map[string]any{"site_id": 1, "from": "2026-03-01", "to": "2026-03-28", "baseline_weeks": 8})
			refused(t, connect(t, srv.URL, "three-days"), "get_anomalies", map[string]any{"site_id": 1, "to": "2026-03-28"}, "at most") // default 30 days
		},
		// An alert's baseline_weeks is the baseline of its unusual condition (only the verdict reaches anyone, after a person
		// approved the alert: T2), not a window the caller reads.
		"save_alert": func(*testing.T) {},
		"get_forecast": func(t *testing.T) { // the history is a baseline; its sum only within the limit
			var f ForecastOutput
			if text := result(t, cs, "get_forecast", map[string]any{"site_id": 1, "to": "2026-03-28", "history_days": 90}, &f); f.HistoryFrom == "" || f.HistoryTotal != nil {
				t.Errorf("forecast over 90 days of history: %s", text)
			}
		},
		"get_digest": func(t *testing.T) {
			if text := result(t, cs, "get_digest", map[string]any{"site_ids": []int{1}, "since": day(60)}, nil); !strings.Contains(text, "at most 31 days") {
				t.Errorf("digest over 60 days: %s", text)
			}
		},
		"list_audit_events": func(t *testing.T) { // since..until (RFC 3339), checked before the REST call
			p := authz.Principal{Cred: authz.Credential{Restrictions: authz.Restrictions{MaxRangeDays: 31}}}
			now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
			if err := auditWindow(p, &AuditInput{Since: "2026-01-01T00:00:00Z"}, now); err == nil || !strings.Contains(err.Error(), "at most 31 days") {
				t.Errorf("audit since 3 months ago: %v", err)
			}
			in := AuditInput{Until: "2026-03-31T00:00:00Z"}
			if err := auditWindow(p, &in, now); err != nil || in.Since != "2026-03-01T00:00:00Z" {
				t.Errorf("audit default since = %q, %v; want 30 days before until", in.Since, err)
			}
		},
		"verify_install": func(t *testing.T) { // a fixed window: clamped, and said so
			var v VerifyInstallOutput
			text := result(t, connect(t, srv.URL, "three-days"), "verify_install", map[string]any{"site_id": 1, "since": day(6)}, &v)
			if !strings.HasPrefix(v.CountedFrom, day(2)) || !slices.ContainsFunc(v.Hints, func(h string) bool { return strings.Contains(h, "at most 3 days") }) {
				t.Errorf("verify_install since 6 days ago with a 3 day limit: %s", text)
			}
		},
	}
	for _, s := range registry {
		args := argNames(s.bind.in)
		if slices.Contains(args, "from") && slices.Contains(args, "to") {
			refused(t, cs, s.Name, map[string]any{"site_id": 1, "site_ids": []int{1}, "from": "2026-01-01", "to": "2026-03-01"}, "at most 31 days")
			// to left out: it counts as today (list_visits read 366 days of visits so, MCPA-1)
			refused(t, cs, s.Name, map[string]any{"site_id": 1, "site_ids": []int{1}, "from": day(40)}, "at most 31 days")
		}
		if i := slices.IndexFunc(args, func(a string) bool { return slices.Contains(windowArgs, a) }); i >= 0 {
			check := cases[s.Name]
			if check == nil {
				t.Errorf("%s takes %s: add a case for how it holds max_range_days", s.Name, args[i])
				continue
			}
			t.Run(s.Name, check)
		}
	}

	// The state tools' health counts are a fixed window too.
	var st SiteStateOutput
	if text := result(t, connect(t, srv.URL, "three-days"), "get_site_state", map[string]any{"site_id": 1}, &st); st.Health == nil ||
		!strings.HasPrefix(st.Health.CountsFrom, day(2)) {
		t.Errorf("site health with a 3 day limit: %s", text)
	}
	// So are a profile's 366 days and an exception group's 90 days; list_error_groups' 90 days before to as well.
	three := connect(t, srv.URL, "three-days")
	var vp VisitorProfileOutput
	if text := result(t, three, "get_visitor_profile", map[string]any{"site_id": 1, "visitor_id": "p1"}, &vp); vp.Visitor == nil ||
		!strings.HasPrefix(vp.Visitor.From.Format(time.DateOnly), day(2)) || !strings.Contains(vp.Note, "at most 3 days") {
		t.Errorf("visitor profile with a 3 day limit: %s", text)
	}
	var ex ExceptionOutput
	if text := result(t, three, "get_exception", map[string]any{"site_id": 1, "fingerprint": "0123456789abcdef"}, &ex); ex.FirstSeen.Format(time.DateOnly) != day(2) ||
		!strings.Contains(ex.Note, "at most 3 days") {
		t.Errorf("exception group with a 3 day limit: %s", text)
	}
	var eg ErrorGroupsOutput
	if text := result(t, three, "list_error_groups", map[string]any{"site_id": 1, "from": day(1), "to": day(1)}, &eg); len(eg.Groups) != 1 ||
		eg.Groups[0].FirstSeen.Format(time.DateOnly) != day(3) || !strings.Contains(eg.Note, "at most 3 days") {
		t.Errorf("error groups of yesterday with a 3 day limit: %s", text)
	}
	var vd semantic.VisitDetail // one visit: read within the limit only (semantic.VisitLog.Visit honours WithSince)
	if text := result(t, three, "get_visit", map[string]any{"site_id": 1, "visit_id": "v1"}, &vd); vd.Start.Format(time.DateOnly) != day(2) {
		t.Errorf("visit with a 3 day limit: %s", text)
	}
	var up VisitorProfileOutput
	if text := result(t, cs, "get_visitor_profile", map[string]any{"site_id": 1, "user_id": strings.Repeat("a", 64)}, &up); up.User == nil ||
		!strings.Contains(up.Note, "at most 31 days") {
		t.Errorf("user profile with a 31 day limit: %s", text)
	}
}

// sinceVisits answers profiles from since (the profile's earliest day, as semantic.VisitLog reads it).
type sinceVisits struct {
	fakeVisits
	since func(context.Context, int) time.Time
}

func (v sinceVisits) Visitor(ctx context.Context, _, _ uint32, _ string) (*semantic.VisitorProfile, uint64, error) {
	return &semantic.VisitorProfile{VisitorID: "p1", Persistent: true, ProfileSummary: semantic.ProfileSummary{From: v.since(ctx, semantic.ProfileDays)}}, 42, nil
}

func (v sinceVisits) User(ctx context.Context, _, _ uint32, id string) (*semantic.UserProfile, error) {
	return &semantic.UserProfile{UserID: id, ProfileSummary: semantic.ProfileSummary{From: v.since(ctx, semantic.ProfileDays)}}, nil
}

// Visit answers with the context's WithSince time as the visit's start (zero without one).
func (v sinceVisits) Visit(ctx context.Context, _, _ uint32, _ string) (*semantic.VisitDetail, uint64, error) {
	return &semantic.VisitDetail{Visit: semantic.Visit{ID: "v1", Start: semantic.SinceOf(ctx)}}, 42, nil
}
