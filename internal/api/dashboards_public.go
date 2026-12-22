package api

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"golang.org/x/sync/singleflight"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

const (
	// shareTokenPrefix marks public dashboard tokens (iam.NewToken format: prefix + 43 base62 + 6 checksum).
	shareTokenPrefix = "adkd_"
	shareTokenLen    = len(shareTokenPrefix) + 43 + 6
	// publicTTL is how long a public dashboard answer is reused (and the longest a revoked link keeps working on
	// another replica).
	publicTTL = time.Minute
	// publicRetryTTL is how long an incomplete answer (widgets busy or failed) is reused: a flood of requests retries
	// every few seconds instead of re-running every query each time.
	publicRetryTTL = 10 * time.Second
	// PublicQueriesPerOrg is the concurrent query budget of all share links of one org, separate from members'
	// (internal/app wires it as Options.PublicEngine).
	PublicQueriesPerOrg = 1
	// publicPerIP limits public dashboard requests per client address (IPv6 per /64) and minute.
	publicPerIP      = 60
	publicCacheLimit = 1000
)

// PublicDashboardInput is the request of getPublicDashboard.
type PublicDashboardInput struct {
	Token string `path:"token" maxLength:"64" doc:"The share token from the public link (/share/d/<token>)."`
}

// PublicDashboard is a dashboard as an anonymous visitor of a share link sees it: layout plus aggregate data.
type PublicDashboard struct {
	Name                 string                `json:"name"`
	SiteName             string                `json:"site_name"`
	Timezone             string                `json:"timezone"`
	Currency             string                `json:"currency"`
	PeriodKey            string                `json:"period_key" doc:"The share's period preset (or custom)."`
	Period               sites.Range           `json:"period"`
	Comparison           *sites.Range          `json:"comparison" doc:"null when comparison is off."`
	Filter               string                `json:"filter" doc:"The frozen filter (Matomo segment syntax); empty = none."`
	Widgets              []sites.Widget        `json:"widgets" nullable:"false"`
	Metrics              []semantic.Metric     `json:"metrics" nullable:"false" doc:"Catalog entries of the metrics the widgets use (goal metrics: their base metric)."`
	Data                 map[string]WidgetData `json:"data" nullable:"false" doc:"Widget id to its data (text widgets have none)."`
	PreviousDaysWithData *int                  `json:"previous_days_with_data" doc:"Days of the comparison period with at least one visit (the deltas' coverage check, design-system T2c); null without a comparison or when it could not be counted."`
	GeneratedAt          time.Time             `json:"generated_at"`
}

// PublicDashboardOutput is the response of getPublicDashboard.
type PublicDashboardOutput struct {
	CacheControl string `header:"Cache-Control"`
	Robots       string `header:"X-Robots-Tag"`
	Body         *PublicDashboard
}

// publicDashboards serves share links: per-IP limit, 60 s answer cache per token (10 s when incomplete; browsers and
// proxies get the same max-age), one build at a time per token, aggregate-only scope.
type publicDashboards struct {
	h      *handlers
	perIP  *iam.Limiter
	flight singleflight.Group // by token hash
	mu     sync.Mutex
	cache  map[string]publicEntry // by token hash
}

type publicEntry struct {
	body        *PublicDashboard
	dashboardID int64
	expires     time.Time
	ttl         time.Duration // publicTTL, or publicRetryTTL when incomplete; also the response's max-age
}

func newPublicDashboards(h *handlers) *publicDashboards {
	return &publicDashboards{h: h, perIP: iam.NewLimiter("public_dashboard_ip", publicPerIP, time.Minute), cache: map[string]publicEntry{}}
}

func (pd *publicDashboards) forget(tokenHash string) {
	pd.mu.Lock()
	defer pd.mu.Unlock()
	delete(pd.cache, tokenHash)
}

func (pd *publicDashboards) forgetDashboard(id int64) {
	pd.mu.Lock()
	defer pd.mu.Unlock()
	for k, e := range pd.cache {
		if e.dashboardID == id {
			delete(pd.cache, k)
		}
	}
}

func (pd *publicDashboards) get(hash string, now time.Time) (publicEntry, bool) {
	pd.mu.Lock()
	defer pd.mu.Unlock()
	e, ok := pd.cache[hash]
	return e, ok && now.Before(e.expires)
}

func (pd *publicDashboards) put(hash string, e publicEntry, now time.Time) {
	pd.mu.Lock()
	defer pd.mu.Unlock()
	if len(pd.cache) >= publicCacheLimit {
		for k, v := range pd.cache {
			if !now.Before(v.expires) {
				delete(pd.cache, k)
			}
		}
		if len(pd.cache) >= publicCacheLimit {
			return // ponytail: full of live entries, skip caching; an LRU if public traffic ever needs it
		}
	}
	pd.cache[hash] = e
}

func (pd *publicDashboards) register(api huma.API) {
	huma.Register(api, op(huma.Operation{
		OperationID: "getPublicDashboard", Method: http.MethodGet, Path: "/api/v1/public/dashboards/{token}",
		Summary: "Read a public dashboard",
		Description: "No authentication: the token of a share link is the credential. Returns the layout and the aggregate " +
			"data of every widget for the link's frozen site, period, comparison and filter. Never returns visitor-level data. " +
			"Cached for 60 seconds, or 10 seconds while some widgets are busy or failed (Cache-Control max-age says which); " +
			"limited to 60 requests per minute per client address. Unknown, expired and revoked links are the same 404.",
		Tags: []string{"dashboards"},
	}, permPublic, false), func(ctx context.Context, in *PublicDashboardInput) (*PublicDashboardOutput, error) {
		now := time.Now()
		key := iam.IPKey(client(ctx).IP)
		if ra, blocked := pd.perIP.Blocked(key, now); blocked {
			return nil, rateLimited(ra)
		}
		pd.perIP.Add(key, now)
		if !validShareToken(in.Token) || pd.h.o.Dashboards == nil {
			return nil, errNotFound("dashboard")
		}
		hash := iam.HashToken(in.Token)
		answer := func(e publicEntry) *PublicDashboardOutput {
			return &PublicDashboardOutput{CacheControl: "public, max-age=" + strconv.Itoa(int(e.ttl/time.Second)),
				Robots: "noindex, nofollow", Body: e.body}
		}
		if e, ok := pd.get(hash, now); ok {
			return answer(e), nil
		}
		// One build per token at a time: concurrent requests wait for it and share its answer.
		v, err, _ := pd.flight.Do(hash, func() (any, error) {
			if e, ok := pd.get(hash, time.Now()); ok { // a build that finished just before
				return e, nil
			}
			// Detached from the first caller's request, whose disconnect must not fail the others; bounded instead.
			bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publicTTL)
			defer cancel()
			body, dashboardID, complete, err := pd.build(bctx, hash, now)
			if err != nil {
				return nil, err
			}
			ttl := publicTTL
			if !complete { // widgets that failed (busy, timeout) are retried after a short pause, not by every request
				ttl = publicRetryTTL
			}
			e := publicEntry{body: body, dashboardID: dashboardID, expires: now.Add(ttl), ttl: ttl}
			pd.put(hash, e, now)
			return e, nil
		})
		if err != nil {
			return nil, err
		}
		return answer(v.(publicEntry)), nil
	})
}

// build loads the share and runs every widget sequentially through Options.PublicEngine, the share links' own
// per-org query budget (members' slots stay free).
func (pd *publicDashboards) build(ctx context.Context, hash string, now time.Time) (*PublicDashboard, int64, bool, error) {
	o := pd.h.o
	sh, d, err := o.Dashboards.DashboardShareByToken(ctx, hash)
	if err != nil {
		if errors.Is(err, sites.ErrDashboardNotFound) {
			return nil, 0, false, errNotFound("dashboard")
		}
		return nil, 0, false, dashboardError(ctx, err)
	}
	ctx = authz.WithTenant(ctx, sh.OrgID) // row-level security: the link's org, found by its token
	list, err := o.Sites.SitesByIDs(ctx, []uint32{sh.SiteID})
	if err != nil || len(list) == 0 || list[0].OrgID != sh.OrgID {
		return nil, 0, false, errNotFound("dashboard")
	}
	s := list[0]
	// A link works only while its dashboard is shared with the organization, where every shares:manage holder sees
	// and revokes it, and while its creator may still publish every site it shows: removed, disabled or demoted, the
	// link stops with them. A group shows its members, each re-checked.
	if d.Visibility == sites.SegmentPrivate || o.IAM == nil {
		return nil, 0, false, errNotFound("dashboard")
	}
	creator, err := o.IAM.CreatorPrincipal(ctx, sh.OrgID, sh.Owner.UserID, sh.Owner.ServiceAccountID)
	if err != nil {
		if !errors.Is(err, iam.ErrNotFound) {
			slog.ErrorContext(ctx, "public dashboard creator", "share_id", sh.ID, "err", err)
		}
		return nil, 0, false, errNotFound("dashboard")
	}
	shown, err := pd.h.publishable(ctx, creator, s)
	if err != nil {
		if !errors.Is(err, sites.ErrGroupMemberDenied) {
			slog.ErrorContext(ctx, "public dashboard sites", "share_id", sh.ID, "err", err)
		}
		return nil, 0, false, errNotFound("dashboard")
	}
	tz := s.Timezone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	y, m, day := now.In(loc).Date()
	cur, prev := sites.SharePeriod(sh.Period, sh.From, sh.To, sh.Compare, time.Date(y, m, day, 0, 0, 0, 0, time.UTC))
	var filters []semantic.Filter
	if sh.Filter != "" {
		if filters, err = o.Catalog.ParseSegment(sh.Filter); err != nil {
			slog.ErrorContext(ctx, "public dashboard filter", "share_id", sh.ID, "err", err)
			return nil, 0, false, huma.Error500InternalServerError("this link's filter is no longer valid")
		}
	}
	run := widgetRun{scope: semantic.Scope{OrgID: s.OrgID, SiteIDs: shown}, site: s, period: cur, previous: prev, filters: filters,
		engine: o.PublicEngine}
	body := &PublicDashboard{Name: d.Name, SiteName: s.Name, Timezone: tz, Currency: s.Currency, PeriodKey: sh.Period,
		Period: cur, Comparison: prev, Filter: sh.Filter, Widgets: d.Widgets, Metrics: widgetMetrics(o.Catalog, d.Widgets),
		Data: map[string]WidgetData{}, GeneratedAt: now}
	complete := true
	for _, w := range d.Widgets {
		if w.Type == sites.WidgetText {
			continue
		}
		data, err := pd.h.runWidget(ctx, run, w)
		switch {
		case err == nil:
			body.Data[w.ID] = *data
		case errors.Is(err, querylimit.ErrBusy), errors.Is(err, context.DeadlineExceeded):
			complete = false
			body.Data[w.ID] = WidgetData{Error: "busy; reload in a moment"}
		default:
			if !errors.Is(err, semantic.ErrInvalidQuery) && !errors.Is(err, semantic.ErrVisitorLevel) {
				complete = false
				slog.ErrorContext(ctx, "public widget", "share_id", sh.ID, "widget", w.ID, "err", err)
			}
			body.Data[w.ID] = WidgetData{Error: "unavailable"}
		}
	}
	// The anonymous page cannot run the coverage query of the in-app check, so the answer carries it (WEBB-5).
	if prev != nil {
		days, err := pd.h.previousDaysWithData(ctx, run)
		if err != nil {
			complete = false // no deltas this time (the page reads null as no coverage); retried with the widgets
			if !errors.Is(err, querylimit.ErrBusy) && !errors.Is(err, context.DeadlineExceeded) {
				slog.ErrorContext(ctx, "public dashboard coverage", "share_id", sh.ID, "err", err)
			}
		} else {
			body.PreviousDaysWithData = &days
		}
	}
	return body, d.ID, complete, nil
}

// previousDaysWithData counts the days of the comparison period with a visit, as useComparability does in the app.
func (h *handlers) previousDaysWithData(ctx context.Context, r widgetRun) (int, error) {
	engine := h.o.Engine
	if r.engine != nil {
		engine = r.engine
	}
	res, err := engine.Run(ctx, r.scope, semantic.Query{SiteIDs: r.scope.SiteIDs, From: r.previous.From, To: r.previous.To,
		Timezone: cmp.Or(r.site.Timezone, "UTC"), Filters: r.filters, Metrics: []string{"visits"}, Interval: "day", Limit: 10000})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, row := range res.Rows {
		if v, ok := toFloat(row[len(row)-1]); ok && v > 0 {
			n++
		}
	}
	return n, nil
}

// publishable returns the sites a public link on s shows, when p may publish all of them (shares:manage): s, or a
// group's members. sites.ErrGroupMemberDenied otherwise. Creating a link and every build of its page check the same.
func (h *handlers) publishable(ctx context.Context, p authz.Principal, s sites.Site) ([]uint32, error) {
	may := func(m sites.Site) bool {
		return authz.Decide(p, authz.SharesManage, authz.Site(m.OrgID, m.ID, m.VisitorLogEnabled)).Allowed()
	}
	if !may(s) {
		return nil, sites.ErrGroupMemberDenied
	}
	list, _, err := sites.ExpandGroups(ctx, h.o.CustomReports, h.o.Sites, []sites.Site{s}, may)
	if err != nil {
		return nil, err
	}
	ids := make([]uint32, len(list))
	for i, m := range list {
		ids[i] = m.ID
	}
	return ids, nil
}

// widgetMetrics lists the catalog entries the widgets show (goal:<id>:<kind> by its kind): the anonymous page has no
// catalog, and names, units and good directions come from it.
func widgetMetrics(c *semantic.Catalog, ws []sites.Widget) []semantic.Metric {
	used := map[string]bool{}
	for _, w := range ws {
		for _, id := range w.Metrics {
			if kind, ok := semantic.GoalMetricKind(id); ok {
				id = kind
			}
			used[id] = true
		}
	}
	return slices.DeleteFunc(c.Metrics(), func(m semantic.Metric) bool { return !used[m.ID] })
}

func validShareToken(t string) bool {
	if len(t) != shareTokenLen || !strings.HasPrefix(t, shareTokenPrefix) {
		return false
	}
	for _, c := range t[len(shareTokenPrefix):] {
		if !('0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

// ShareLookup finds an active share link by token hash (DashboardStore.DashboardShareByToken).
type ShareLookup interface {
	DashboardShareByToken(ctx context.Context, tokenHash string) (sites.DashboardShare, sites.Dashboard, error)
}

// ShareFrame wraps the SPA handler for GET /share/d/{token}: the page may be framed only by the link's embed
// origins (frame-ancestors from its allowlist, else the default 'none'), is never indexed, and sends no referrer.
// It rewrites the Content-Security-Policy set by web.SecurityHeaders, which runs first. Lookups are cached for a
// minute (negative ones too), so loading the page costs at most one query per link and minute.
func ShareFrame(store ShareLookup, next http.Handler) http.Handler {
	type entry struct {
		origins []string
		expires time.Time
	}
	var (
		mu    sync.Mutex
		cache = map[string]entry{}
	)
	origins := func(r *http.Request, token string) []string {
		if !validShareToken(token) {
			return nil
		}
		hash, now := iam.HashToken(token), time.Now()
		mu.Lock()
		e, ok := cache[hash]
		mu.Unlock()
		if ok && now.Before(e.expires) {
			return e.origins
		}
		sh, _, err := store.DashboardShareByToken(r.Context(), hash)
		if err != nil && !errors.Is(err, sites.ErrDashboardNotFound) {
			slog.WarnContext(r.Context(), "share frame lookup", "err", err)
			return nil // not cached: a database blip must not stick
		}
		mu.Lock()
		defer mu.Unlock()
		if len(cache) >= publicCacheLimit {
			clear(cache) // ponytail: drop all when full; an LRU if share traffic ever needs it
		}
		cache[hash] = entry{origins: sh.EmbedOrigins, expires: now.Add(publicTTL)}
		return sh.EmbedOrigins
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Robots-Tag", "noindex, nofollow")
		h.Set("Referrer-Policy", "no-referrer")
		if list := origins(r, r.PathValue("token")); len(list) > 0 {
			csp := h.Get("Content-Security-Policy")
			h.Set("Content-Security-Policy", strings.Replace(csp, "frame-ancestors 'none'", "frame-ancestors "+strings.Join(list, " "), 1))
		}
		next.ServeHTTP(w, r)
	})
}
