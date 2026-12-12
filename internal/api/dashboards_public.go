package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"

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
	Name        string                `json:"name"`
	SiteName    string                `json:"site_name"`
	Timezone    string                `json:"timezone"`
	Currency    string                `json:"currency"`
	PeriodKey   string                `json:"period_key" doc:"The share's period preset (or custom)."`
	Period      sites.Range           `json:"period"`
	Comparison  *sites.Range          `json:"comparison" doc:"null when comparison is off."`
	Filter      string                `json:"filter" doc:"The frozen filter (Matomo segment syntax); empty = none."`
	Widgets     []sites.Widget        `json:"widgets" nullable:"false"`
	Data        map[string]WidgetData `json:"data" nullable:"false" doc:"Widget id to its data (text widgets have none)."`
	GeneratedAt time.Time             `json:"generated_at"`
}

// PublicDashboardOutput is the response of getPublicDashboard.
type PublicDashboardOutput struct {
	CacheControl string `header:"Cache-Control"`
	Robots       string `header:"X-Robots-Tag"`
	Body         *PublicDashboard
}

// publicDashboards serves share links: per-IP limit, 60 s answer cache per token, aggregate-only scope.
type publicDashboards struct {
	h     *handlers
	perIP *iam.Limiter
	mu    sync.Mutex
	cache map[string]publicEntry // by token hash
}

type publicEntry struct {
	body        *PublicDashboard
	dashboardID int64
	expires     time.Time
}

func newPublicDashboards(h *handlers) *publicDashboards {
	return &publicDashboards{h: h, perIP: iam.NewLimiter(publicPerIP, time.Minute), cache: map[string]publicEntry{}}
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

func (pd *publicDashboards) get(hash string, now time.Time) *PublicDashboard {
	pd.mu.Lock()
	defer pd.mu.Unlock()
	if e, ok := pd.cache[hash]; ok && now.Before(e.expires) {
		return e.body
	}
	return nil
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
			"Cached for 60 seconds; limited to 60 requests per minute per client address. Unknown, expired and revoked links " +
			"are the same 404.",
		Tags: []string{"dashboards"},
	}, permPublic, false), func(ctx context.Context, in *PublicDashboardInput) (*PublicDashboardOutput, error) {
		now := time.Now()
		key := iam.IPKey(client(ctx).IP)
		if ra, blocked := pd.perIP.Blocked(key, now); blocked {
			return nil, rateLimited(ra)
		}
		pd.perIP.Add(key, now)
		out := &PublicDashboardOutput{CacheControl: "public, max-age=60", Robots: "noindex, nofollow"}
		if !validShareToken(in.Token) || pd.h.o.Dashboards == nil {
			return nil, errNotFound("dashboard")
		}
		hash := iam.HashToken(in.Token)
		if body := pd.get(hash, now); body != nil {
			out.Body = body
			return out, nil
		}
		body, dashboardID, complete, err := pd.build(ctx, hash, now)
		if err != nil {
			return nil, err
		}
		if complete { // widgets that failed (busy, timeout) are retried by the next request
			pd.put(hash, publicEntry{body: body, dashboardID: dashboardID, expires: now.Add(publicTTL)}, now)
		}
		out.Body = body
		return out, nil
	})
}

// build loads the share and runs every widget sequentially (the org's query limit stays free for its members).
func (pd *publicDashboards) build(ctx context.Context, hash string, now time.Time) (*PublicDashboard, int64, bool, error) {
	o := pd.h.o
	sh, d, err := o.Dashboards.DashboardShareByToken(ctx, hash)
	if err != nil {
		if errors.Is(err, sites.ErrDashboardNotFound) {
			return nil, 0, false, errNotFound("dashboard")
		}
		return nil, 0, false, dashboardError(ctx, err)
	}
	list, err := o.Sites.SitesByIDs(ctx, []uint32{sh.SiteID})
	if err != nil || len(list) == 0 || list[0].OrgID != sh.OrgID {
		return nil, 0, false, errNotFound("dashboard")
	}
	s := list[0]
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
	run := widgetRun{scope: semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID}}, site: s, period: cur, previous: prev, filters: filters}
	body := &PublicDashboard{Name: d.Name, SiteName: s.Name, Timezone: tz, Currency: s.Currency, PeriodKey: sh.Period,
		Period: cur, Comparison: prev, Filter: sh.Filter, Widgets: d.Widgets, Data: map[string]WidgetData{}, GeneratedAt: now}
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
	return body, d.ID, complete, nil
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
