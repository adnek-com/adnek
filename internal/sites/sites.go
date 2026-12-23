// Package sites provides the Site model and an in-memory, periodically refreshed site registry.
// The collector validates incoming events against it without touching the database per request.
package sites

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Site is a website, an app or a group of them (Kind); "site" is the technical word for all three.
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
	TrackingHostStrict bool `json:"tracking_host_strict" doc:"Accept events for this site only when they arrive via tracking_host (dropped otherwise, reason tracking_host). Applies once the host is verified."`
	// TrackingHostVerified: the org proved the host by DNS TXT (hostproof.go); until then it is pending (ServedHost).
	TrackingHostVerified bool `json:"tracking_host_verified" doc:"The organization proved control of tracking_host with a DNS TXT record (verifyTrackingHost). A pending host is not served: the snippet and the collector use the adnek host until it is verified."`
	// Kind is what the site is (features.go): website, app or group. Chosen at creation, never changed.
	Kind string `json:"kind" enum:"website,app,group" doc:"What it is: website, app (a mobile or desktop app; its domain and hosts are app ids) or group (a saved set of websites and apps reported together, listed in site_ids; never tracked, no domain). Chosen at creation."`
	// Features are the features that are on, comma-separated in display order (a string keeps Site comparable;
	// api.Site lists them). Use FeatureList, HasFeature, SetFeatures.
	Features string `json:"-"`
	// SiteIDs are a group's members. Set by the API (api.MarkGroups), unset in the store's site rows. A pointer keeps
	// Site comparable.
	SiteIDs *[]uint32 `json:"site_ids,omitempty" doc:"Groups only: the websites and apps in the group (site ids), all of the group's organization."`
	// All marks the automatic group "All websites and apps" of the org: its members are every website and app of
	// the org, resolved at query time; it cannot be changed or deleted.
	All bool `json:"all" doc:"true for the automatic group of every website and app of the organization (All websites and apps), false for every other site. Its members are resolved at query time; it is listed only for callers who can read every member (and only once the organization has two websites or apps) and cannot be changed or deleted."`
	// CrossSite is the website's or app's include switch of the org's cross-site visitors setting.
	CrossSite bool `json:"cross_site" doc:"Websites and apps: included in the organization's cross-site visitors setting (default true): visitor identity is shared with the other included websites and apps while the setting is on. False for groups."`
	// HeatmapSample is the percent of page loads that capture heatmap data while the heatmaps feature is on (0 when
	// not loaded: DefaultHeatmapSample).
	HeatmapSample int `json:"heatmap_sample,omitempty" minimum:"0" maximum:"100" doc:"Websites: percent of page loads that capture heatmap data (clicks, moves, scroll reach) while the heatmaps feature is on, 1-100 (default 10). Part of the snippet (data-heatmaps)."`
	// SearchParams are the query parameters that mark a pageview as a site search;
	// comma-separated, lower case (a string keeps Site comparable); loaded for the registry, "" elsewhere.
	SearchParams string `json:"-"`
	// Privacy is loaded for the registry (collector, retention); nil means the defaults. Use PrivacySettings.
	Privacy *Privacy `json:"-"`
	// Identity is the cross-site visitor identity that applies to the site (groups.go, AttachCrossSite); loaded for
	// the registry only. nil: the org's setting is off, the site is not included, or a compliance preset pauses it.
	Identity *CrossSiteIdentity `json:"-"`
	// Trashed marks a site in the trash among the registry's loaded sites (only ID and OrgID are set): the registry
	// keeps it out of every lookup and the collector drops its events (reason site_deleted).
	Trashed bool `json:"-"`
}

// TrashRetention is how long a deleted site stays in the trash, restorable, before it and its data are deleted for good.
const TrashRetention = 30 * 24 * time.Hour

// TrashedSite is a site in the trash.
type TrashedSite struct {
	ID        uint32    `json:"id"`
	OrgID     uint32    `json:"org_id"`
	Name      string    `json:"name"`
	Domain    string    `json:"domain"`
	Kind      string    `json:"kind" enum:"website,app,group"`
	DeletedAt time.Time `json:"deleted_at"`
	PurgeAt   time.Time `json:"purge_at" doc:"When it and all its data are deleted for good, unless restored before."`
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

	mu      sync.RWMutex
	byID    map[uint32]Site
	byOrg   map[uint32][]Site // the sites of byID by org
	hosts   map[string]uint32 // tracking host -> org id (one org per host, enforced by the database)
	trashed map[uint32]Site   // sites in the trash (Site.Trashed): never looked up, their events are dropped
	creds   Credentials       // keys.go
	loaded  bool
	maxID   uint32 // the highest site id of the last refresh, trashed sites included (Lookup)

	loadCreds   CredentialLoader // nil: no ingest credentials
	recordUsage UsageRecorder
	unknown     negCache // credential hashes a reload did not find (keys.go)
	usedMu      sync.Mutex
	used        map[[2]int64]bool // {0 key | 1 token, id} seen since the last periodic refresh

	missMu   sync.Mutex  // serialises on-demand refreshes (singleflight)
	lastMiss time.Time   // start of the last on-demand refresh
	idMissed atomic.Bool // an id reload found nothing: no more until the next periodic refresh (Lookup)
}

// MissRefreshInterval bounds on-demand refreshes triggered by unknown site ids (see Lookup).
const MissRefreshInterval = 2 * time.Second

const missRefreshTimeout = 3 * time.Second

// missIDWindow is how far above the highest known site id an unknown id still reloads the sites (Lookup): sites
// created since the last refresh, with room for ids a sequence skipped.
// ponytail: a burst of more new sites than this between two periodic refreshes waits for the next one.
const missIDWindow = 1000

// NewRegistry creates a registry. Call Refresh once before serving, then Run in the background.
func NewRegistry(load Loader, interval time.Duration, log *slog.Logger) *Registry {
	return &Registry{load: load, interval: interval, log: log, byID: map[uint32]Site{}}
}

// Refresh reloads all sites and, with UseCredentials, the ingest credentials. On an error nothing changes.
func (r *Registry) Refresh(ctx context.Context) error {
	list, err := r.load(ctx)
	if err != nil {
		return err
	}
	m := make(map[uint32]Site, len(list))
	hosts := map[string]uint32{}
	byOrg := map[uint32][]Site{}
	trashed := map[uint32]Site{}
	maxID := uint32(0)
	for _, s := range list {
		maxID = max(maxID, s.ID)
		if s.Trashed {
			trashed[s.ID] = s
			continue
		}
		m[s.ID] = s
		byOrg[s.OrgID] = append(byOrg[s.OrgID], s)
		if h := s.ServedHost(); h != "" {
			hosts[h] = s.OrgID
		}
	}
	var creds Credentials
	if r.loadCreds != nil {
		// Trashed sites included: their ingest tokens stay valid, so their events are dropped (site_deleted), not refused.
		if creds, err = r.loadCreds(ctx, list); err != nil {
			return err
		}
	}
	r.mu.Lock()
	r.byID, r.byOrg, r.hosts, r.trashed, r.creds, r.loaded, r.maxID = m, byOrg, hosts, trashed, creds, true, maxID
	r.mu.Unlock()
	r.unknown.forget(creds)
	return nil
}

// Run refreshes periodically until ctx is done, after storing the credentials' usage (UseCredentials). Refresh errors
// are logged; the last good state is kept.
func (r *Registry) Run(ctx context.Context) error {
	t := time.NewTicker(r.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
			r.storeUsage(ctx)
			if err := r.Refresh(ctx); err != nil {
				if ctx.Err() == nil {
					r.log.Warn("site registry refresh failed", "err", err)
				}
			} else {
				r.idMissed.Store(false)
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

// Trashed reports whether site id is in the trash (as of the last refresh).
func (r *Registry) Trashed(id uint32) bool {
	_, ok := r.TrashedSite(id)
	return ok
}

// TrashedSite returns site id while it is in the trash (as of the last refresh): only its ID and OrgID are set.
func (r *Registry) TrashedSite(id uint32) (Site, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.trashed[id]
	return s, ok
}

// Lookup is Get, but on a miss it reloads the sites first, so a site created since the last periodic
// refresh is accepted right away. Concurrent misses share one reload and reloads start at most once per
// MissRefreshInterval, so floods of random ids cannot hammer the database. A site in the trash is a miss without a
// reload (its traffic would reload every interval for 30 days); a restore refreshes the registry of its own process
// (api.Options.SitesChanged), the others see it with their next periodic refresh. Only ids just above the highest
// known one reload (new sites get the next ids); others, such as random ids from unauthenticated clients, are a miss
// without a reload until the next periodic refresh. So is every id once such a reload did not find its id: a client
// sending the next free id cannot keep the registry reloading.
// ponytail: a site created in another process after such a miss waits for the next periodic refresh
// (ADNEK_SITE_REFRESH_INTERVAL); the process that creates it refreshes at once (api.Options.SitesChanged).
func (r *Registry) Lookup(ctx context.Context, id uint32) (Site, bool) {
	if s, ok := r.Get(id); ok || r.Trashed(id) {
		return s, ok
	}
	r.mu.RLock()
	newID := !r.loaded || (id > r.maxID && id-r.maxID <= missIDWindow)
	r.mu.RUnlock()
	if !newID || r.idMissed.Load() {
		return Site{}, false
	}
	if !r.refreshOnMiss(ctx, false) {
		return r.Get(id) // another caller reloaded (or the reload failed)
	}
	s, ok := r.Get(id)
	if !ok {
		r.idMissed.Store(true)
	}
	return s, ok
}

// refreshOnMiss reloads the sites (credsOnly: only the ingest credentials), at most once per MissRefreshInterval;
// concurrent callers share one reload. It reports whether a reload ran and succeeded.
func (r *Registry) refreshOnMiss(ctx context.Context, credsOnly bool) bool {
	r.missMu.Lock()
	defer r.missMu.Unlock()
	if time.Since(r.lastMiss) < MissRefreshInterval {
		return false
	}
	r.lastMiss = time.Now()
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), missRefreshTimeout)
	defer cancel()
	refresh := r.Refresh
	if credsOnly {
		refresh = r.refreshCreds
	}
	if err := refresh(rctx); err != nil {
		r.log.Warn("site registry refresh on a miss failed", "creds_only", credsOnly, "err", err)
		return false
	}
	return true
}

// OrgSites returns the sites of org orgID (with their privacy settings, hence allowed hosts), in no particular order.
func (r *Registry) OrgSites(orgID uint32) []Site {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.byOrg[orgID])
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
	r.refreshOnMiss(ctx, false)
	return r.IsTrackingHost(host)
}

// Ready reports whether the registry was loaded at least once.
func (r *Registry) Ready() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.loaded
}
