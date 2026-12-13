// Package sites provides the Site model and an in-memory, periodically refreshed site registry.
// The collector validates incoming events against it without touching the database per request.
package sites

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"
)

// Site is a tracked website/app.
type Site struct {
	ID       uint32 `json:"id"`
	OrgID    uint32 `json:"org_id"`
	Name     string `json:"name"`
	Domain   string `json:"domain"`
	Timezone string `json:"timezone"`
	Currency string `json:"currency" doc:"ISO 4217 code of the site's revenue values, e.g. EUR" pattern:"^[A-Z]{3}$"`
	// VisitorLogEnabled is the site switch for visitor-level data (visits:read).
	VisitorLogEnabled bool `json:"visitor_log_enabled" doc:"Whether visitor-level data (visits log, profiles) may be read on this site"`
	// TrackingHost is the site's first-party tracking host (docs/tracking/multi-domain.md); "" = the instance's own host.
	TrackingHost string `json:"tracking_host" doc:"First-party host that serves adnek.js and receives the events of this site, e.g. adnek.example.com for www.example.com; empty: the adnek host of ADNEK_BASE_URL. Must share the site domain's registrable domain."`
	// TrackingHostStrict: the collector drops events for this site that do not arrive via TrackingHost.
	TrackingHostStrict bool `json:"tracking_host_strict" doc:"Accept events for this site only when they arrive via tracking_host (dropped otherwise, reason tracking_host)."`
	// EcommerceEnabled shows the Ecommerce reports; tracking works either way.
	// Since migration 00028 it mirrors the ecommerce module (SetModules keeps both in step).
	EcommerceEnabled bool `json:"ecommerce_enabled" doc:"Whether the ecommerce module is on, i.e. the UI shows the Ecommerce reports (Sales, Products, Categories, Orders). Same as modules containing ecommerce. Ecommerce events are accepted either way."`
	// Profile is what the site is (modules.go): it seeded the modules and sets the initial navigation state.
	Profile string `json:"profile" enum:"website,shop,saas,landing,app" doc:"What the site is: website, shop, saas, landing or app (a mobile or desktop app; its domain and hosts are app ids). Chosen at creation; it seeded the modules and the initial navigation."`
	// Modules are the feature modules that are on, comma-separated in display order (a string keeps Site
	// comparable; api.Site lists them). Use ModuleList, HasModule, SetModules.
	Modules string `json:"-"`
	// Rollup marks a roll-up: a virtual site that reports on RollupSiteIDs. Set by the API
	// (api.MarkRollups), unset in the store's site rows. A pointer keeps Site comparable.
	Rollup        bool      `json:"rollup,omitempty" doc:"A roll-up: a virtual site that reports on the sites in rollup_site_ids; it is never tracked."`
	RollupSiteIDs *[]uint32 `json:"rollup_site_ids,omitempty" doc:"Roll-ups only: the member sites, all of the roll-up's organization."`
	// SearchParams are the query parameters that mark a pageview as a site search;
	// comma-separated, lower case (a string keeps Site comparable); loaded for the registry, "" elsewhere.
	SearchParams string `json:"-"`
	// Privacy is loaded for the registry (collector, retention); nil means the defaults. Use PrivacySettings.
	Privacy *Privacy `json:"-"`
	// Group is the site's site group with the identity mechanisms that apply to it (groups.go, AttachGroups); loaded
	// for the registry only. nil: not in a group, or paused by a conflicting preset.
	Group *GroupIdentity `json:"-"`
}

// locations caches time.LoadLocation by zone name (it parses the zone data on every call).
var locations sync.Map

// Location returns the site's time zone, UTC when it is unset or unknown.
func (s Site) Location() *time.Location { return Location(s.Timezone) }

// Location returns the zone named tz (cached), UTC when it is "" or unknown.
func Location(tz string) *time.Location {
	if tz == "" || tz == "UTC" {
		return time.UTC
	}
	if l, ok := locations.Load(tz); ok {
		return l.(*time.Location)
	}
	l, err := time.LoadLocation(tz)
	if err != nil || tz == "Local" {
		l = time.UTC
	}
	locations.Store(tz, l)
	return l
}

// iso4217 lists active ISO 4217 currency codes (without funds, metals and test codes) plus recently
// withdrawn ones that sites may still report in.
const iso4217 = "AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP " +
	"BYN BZD CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP " +
	"GMD GNF GTQ GYD HKD HNL HRK HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD " +
	"KZT LAK LBP LKR LRD LSL LYD MAD MDL MGA MKD MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR " +
	"NZD OMR PAB PEN PGK PHP PKR PLN PYG QAR RON RSD RUB RWF SAR SBD SCR SDG SEK SGD SHP SLE SLL SOS SRD SSP " +
	"STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS UAH UGX USD UYU UZS VES VND VUV WST XAF XCD XCG XOF " +
	"XPF YER ZAR ZMW ZWG ZWL"

// ValidCurrency reports whether code is a known ISO 4217 currency code (upper case, e.g. "EUR").
func ValidCurrency(code string) bool {
	return len(code) == 3 && strings.Contains(" "+iso4217+" ", " "+code+" ")
}

// Activity is when a site received its first and its latest event.
type Activity struct{ FirstEventAt, LastEventAt time.Time }

// ActivityFunc returns the activity of an org's sites, keyed by site id; sites without events are absent. need
// lists the sites the caller shows: a cache reloads sooner while one of them has no event yet (ActivityCache).
type ActivityFunc func(ctx context.Context, orgID uint32, need ...uint32) (map[uint32]Activity, error)

// EmptyActivityTTL bounds how long a cached result may hide a needed site's first event: the setup wizard and
// the tracking status poll every 5 s and should show the first event within one poll, not after the full ttl.
// ponytail: an org with a never-tracked site reloads its activity at most every 5 s while someone lists it;
// store first/last event times per site (written by the worker) if that scan ever shows up in profiles.
const EmptyActivityTTL = 5 * time.Second

// ActivityCache caches loaded activity per org for ttl, so listing sites does not scan events per request.
// ponytail: entries are never evicted (one small map per org that listed sites); add eviction for many orgs.
type ActivityCache struct {
	load func(ctx context.Context, orgID uint32) (map[uint32]Activity, error)
	ttl  time.Duration

	mu sync.Mutex
	m  map[uint32]cachedActivity
}

type cachedActivity struct {
	at  time.Time
	act map[uint32]Activity
}

// NewActivityCache wraps load with a per-org cache of the given ttl.
func NewActivityCache(load func(ctx context.Context, orgID uint32) (map[uint32]Activity, error), ttl time.Duration) *ActivityCache {
	return &ActivityCache{load: load, ttl: ttl, m: map[uint32]cachedActivity{}}
}

// Activity returns the cached activity of org orgID, loading it when missing or older than ttl, or older than
// EmptyActivityTTL while a site in need has no event in it. Errors are not cached. The returned map is shared
// and must not be modified. It implements ActivityFunc.
func (c *ActivityCache) Activity(ctx context.Context, orgID uint32, need ...uint32) (map[uint32]Activity, error) {
	c.mu.Lock()
	e, ok := c.m[orgID]
	c.mu.Unlock()
	ttl := c.ttl
	for _, id := range need {
		if _, seen := e.act[id]; !seen {
			ttl = min(ttl, EmptyActivityTTL)
			break
		}
	}
	if ok && time.Since(e.at) < ttl {
		return e.act, nil
	}
	act, err := c.load(ctx, orgID)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.m[orgID] = cachedActivity{at: time.Now(), act: act}
	c.mu.Unlock()
	return act, nil
}

// Loader loads all sites (typically from PostgreSQL).
type Loader func(ctx context.Context) ([]Site, error)

// Registry caches all sites in memory and refreshes them periodically.
type Registry struct {
	load     Loader
	interval time.Duration
	log      *slog.Logger

	mu     sync.RWMutex
	byID   map[uint32]Site
	hosts  map[string]uint32 // tracking host -> org id (one org per host, enforced by the database)
	loaded bool

	missMu   sync.Mutex // serialises on-demand refreshes (singleflight)
	lastMiss time.Time  // start of the last on-demand refresh
}

// MissRefreshInterval bounds on-demand refreshes triggered by unknown site ids (see Lookup).
const MissRefreshInterval = 2 * time.Second

const missRefreshTimeout = 3 * time.Second

// NewRegistry creates a registry. Call Refresh once before serving, then Run in the background.
func NewRegistry(load Loader, interval time.Duration, log *slog.Logger) *Registry {
	return &Registry{load: load, interval: interval, log: log, byID: map[uint32]Site{}}
}

// Refresh reloads all sites.
func (r *Registry) Refresh(ctx context.Context) error {
	list, err := r.load(ctx)
	if err != nil {
		return err
	}
	m := make(map[uint32]Site, len(list))
	hosts := map[string]uint32{}
	for _, s := range list {
		m[s.ID] = s
		if s.TrackingHost != "" {
			hosts[s.TrackingHost] = s.OrgID
		}
	}
	r.mu.Lock()
	r.byID, r.hosts, r.loaded = m, hosts, true
	r.mu.Unlock()
	return nil
}

// Run refreshes periodically until ctx is done. Refresh errors are logged; the last good state is kept.
func (r *Registry) Run(ctx context.Context) error {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			if err := r.Refresh(ctx); err != nil && ctx.Err() == nil {
				r.log.Warn("site registry refresh failed", "err", err)
			}
		}
	}
}

// Get returns the site with the given id.
func (r *Registry) Get(id uint32) (Site, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.byID[id]
	return s, ok
}

// Lookup is Get, but on a miss it reloads the sites first, so a site created since the last periodic
// refresh is accepted right away. Concurrent misses share one reload and reloads start at most once per
// MissRefreshInterval, so floods of random ids cannot hammer the database.
func (r *Registry) Lookup(ctx context.Context, id uint32) (Site, bool) {
	if s, ok := r.Get(id); ok {
		return s, true
	}
	r.refreshOnMiss(ctx)
	return r.Get(id)
}

// refreshOnMiss reloads the sites, at most once per MissRefreshInterval; concurrent callers share one reload.
func (r *Registry) refreshOnMiss(ctx context.Context) {
	r.missMu.Lock()
	defer r.missMu.Unlock()
	if time.Since(r.lastMiss) < MissRefreshInterval {
		return
	}
	r.lastMiss = time.Now()
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), missRefreshTimeout)
	defer cancel()
	if err := r.Refresh(rctx); err != nil {
		r.log.Warn("site registry refresh on unknown site failed", "err", err)
	}
}

// OrgSites returns the sites of org orgID (with their privacy settings, hence allowed hosts), in no particular order.
// ponytail: scans every site of the instance per call (the semantic engine calls it per query for the own-network
// channel); index the sites by org in Refresh if instances grow to many thousands of sites.
func (r *Registry) OrgSites(orgID uint32) []Site {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []Site
	for _, s := range r.byID {
		if s.OrgID == orgID {
			out = append(out, s)
		}
	}
	return out
}

// AllSites returns every site, in no particular order (the rollup job computes local days per site time zone).
func (r *Registry) AllSites() []Site {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Site, 0, len(r.byID))
	for _, s := range r.byID {
		out = append(out, s)
	}
	return out
}

// IsTrackingHost reports whether host (lower case, no port) is the tracking host of a site. Cheap: the HTTP layer
// calls it per request.
func (r *Registry) IsTrackingHost(host string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.hosts[host]
	return ok
}

// LookupTrackingHost is IsTrackingHost, but reloads the sites on a miss like Lookup (rate-limited), so a host
// configured in another process is known at once (on-demand TLS asks for a certificate on the first request).
func (r *Registry) LookupTrackingHost(ctx context.Context, host string) bool {
	if r.IsTrackingHost(host) {
		return true
	}
	r.refreshOnMiss(ctx)
	return r.IsTrackingHost(host)
}

// Ready reports whether the registry was loaded at least once.
func (r *Registry) Ready() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.loaded
}
