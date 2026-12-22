package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/sync/errgroup"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// State tools (MCP concept §7 "Zustand"): get_access, get_org_state, get_site_state. Overviews, so an agent needs
// one call instead of twenty; counts and settings only, never a secret or another principal's data.

// StateStore reads what the state and tracking tools show beyond the sites: privacy settings (read only), publishable
// key metadata (never the key), webhook and member counts, and the cross-site hosts of the snippet. *postgres.DB.
type StateStore interface {
	GetPrivacy(ctx context.Context, orgID, siteID uint32) (sites.Privacy, error)
	ListSiteKeys(ctx context.Context, orgID, siteID uint32) ([]sites.Key, error)
	ListEventWebhooks(ctx context.Context, orgID, siteID uint32) ([]notify.EventWebhook, error)
	ListMembers(ctx context.Context, orgID uint32) ([]iam.Member, error)
	CrossSiteHosts(ctx context.Context, orgID uint32) ([]string, error)
	// CountByCredential counts the org's audit events of action per credential type since each of since.
	CountByCredential(ctx context.Context, orgID uint32, action string, since ...time.Time) (map[string][]int64, error)
	// SiteConfigCounts counts the goals, funnels, segments, dashboards, alerts and event webhooks of every site of the org
	// (in that order) as the per-site lists do, segments and dashboards as owner o sees them.
	SiteConfigCounts(ctx context.Context, orgID uint32, o sites.Owner) (map[uint32][]int64, error)
}

// maxStateSites caps the websites and apps get_org_state reports on: their health counts come from one query per
// healthChunk sites, their configuration counts from one Postgres query (StateStore.SiteConfigCounts).
const maxStateSites = 200

// healthChunk caps the sites of one health query: 50 sites × 8 days × 24 hours stay under the engine's 10000 rows.
const healthChunk = 50

// each runs f(0) … f(n-1), at most Options.SiteParallel (default 4) at once. Their analytics queries still pass
// the per-org query limit (querylimit), which queues or refuses what exceeds it.
func (t tools) each(n int, f func(i int)) {
	var g errgroup.Group
	g.SetLimit(cmp.Or(t.o.SiteParallel, 4))
	for i := range n {
		g.Go(func() error {
			defer recovered(context.Background(), "each")
			f(i)
			return nil
		})
	}
	_ = g.Wait()
}

// AccessOutput is the result of get_access.
type AccessOutput struct {
	Principal    string             `json:"principal" doc:"user or service_account."`
	Credential   string             `json:"credential" doc:"personal_token, service_token, oauth, stdio, ..."`
	OrgID        uint32             `json:"org_id"`
	Role         string             `json:"role" doc:"Organization role; empty when access comes from site grants only."`
	VisitorData  bool               `json:"visitor_data" doc:"The role's visitor data add-on."`
	Scopes       []string           `json:"scopes" doc:"The credential's scopes; null = every permission of the role."`
	SiteIDs      []uint32           `json:"credential_site_ids,omitempty" doc:"The credential is limited to these sites."`
	OrgPerms     []string           `json:"org_permissions" doc:"Tool permissions you hold on the organization."`
	Sites        []AccessSite       `json:"sites"`
	Policy       MCPPolicy          `json:"policy"`
	Tools        []string           `json:"tools" doc:"Tools you can call now."`
	StepUp       []string           `json:"step_up_tools" doc:"Tools your role and the policy allow but your token's scopes do not: re-authorize with the scope."`
	Tiers        []string           `json:"tiers" doc:"Release tiers of the callable tools as your calls run (T0 runs directly; write_mode propose turns confirmations into approvals, write_without_confirmation skips confirmations)."`
	Limits       AccessLimits       `json:"limits"`
	Restrictions authz.Restrictions `json:"restrictions" doc:"Your credential's own MCP restrictions (toolsets, denied data classes, write mode read/propose/direct, longest period, call limits); tools they rule out are not in tools."`
}

// AccessSite is a site you can see, with the tool permissions you hold on it.
type AccessSite struct {
	ID          uint32   `json:"id"`
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	SiteRole    string   `json:"site_role,omitempty" doc:"A site grant's role on top of the organization role."`
	Permissions []string `json:"permissions"`
}

// MCPPolicy is the organization's MCP policy (changed only in the UI).
type MCPPolicy struct {
	MCPEnabled  bool     `json:"mcp_enabled"`
	Ceiling     []string `json:"mcp_scope_ceiling" doc:"The most any credential may do over MCP."`
	DenyClasses []string `json:"mcp_deny_classes" doc:"Data classes no MCP client of the organization may read (visitor, commerce, error_text)."`
}

// AccessLimits are the result limits of this server and the caller's call limits.
type AccessLimits struct {
	MaxRows int         `json:"max_rows" doc:"Rows per query page (next_cursor pages on)."`
	Calls   []CallUsage `json:"calls" doc:"Your credential's call limits (restrictions.limits) with the calls counted in their current window, this one included; empty without limits."`
}

// CallUsage is one call limit of the caller's credential and its use.
type CallUsage struct {
	Limit string `json:"limit" doc:"per_min, per_day, writes_per_hour or read_bytes_per_day."`
	Max   int    `json:"max"`
	Used  int    `json:"used" doc:"Calls (read_bytes_per_day: bytes read) counted in the current window across /mcp, /mcp/readonly and stdio (per process without Valkey)."`
}

// Counts are a window's tracked actions.
type Counts struct {
	Visits    int64 `json:"visits"`
	Pageviews int64 `json:"pageviews" doc:"Pageviews; screen views in apps."`
	Events    int64 `json:"events" doc:"Custom events."`
}

// Drops are the events the collector dropped in the last hour, by reason (codes only).
type Drops struct {
	Available bool            `json:"available" doc:"false: this server cannot see the collector's counts."`
	Dropped   int64           `json:"dropped"`
	Reasons   []api.DropCount `json:"reasons"`
}

// Health is a website's or app's tracking health.
type Health struct {
	Status      string     `json:"status" doc:"receiving (an event in the last 24 hours), quiet (events, but none in 24 hours) or no_data."`
	LastEventAt *time.Time `json:"last_event_at"`
	Last24h     *Counts    `json:"last_24h,omitempty" doc:"Omitted without stats:read."`
	Last7d      *Counts    `json:"last_7d,omitempty" doc:"Omitted without stats:read."`
	Drops       Drops      `json:"drops_last_hour"`
	CountsFrom  string     `json:"counts_from,omitempty" doc:"Set when this connection's max_range_days is shorter than the windows: last_24h and last_7d count only from this time (UTC)."`
}

// ConfigCounts counts a site's configuration.
type ConfigCounts struct {
	Goals      int `json:"goals"`
	Funnels    int `json:"funnels"`
	Segments   int `json:"segments"`
	Dashboards int `json:"dashboards"`
	Alerts     int `json:"alerts"`
	Webhooks   int `json:"webhooks"`
}

// SiteSummary is one website or app in get_org_state.
type SiteSummary struct {
	ID      uint32        `json:"id"`
	Name    string        `json:"name"`
	Kind    string        `json:"kind"`
	Domain  string        `json:"domain"`
	SiteURL string        `json:"site_url" doc:"The site's reports in the adnek UI."`
	Health  Health        `json:"health"`
	Config  *ConfigCounts `json:"config,omitempty" doc:"Omitted without stats:read."`
}

// MCPCalls counts an organization's MCP tool calls of one credential type.
type MCPCalls struct {
	Last24h int64 `json:"last_24h"`
	Last7d  int64 `json:"last_7d"`
}

// OrgStateOutput is the result of get_org_state.
type OrgStateOutput struct {
	OrgID     uint32              `json:"org_id"`
	Policy    MCPPolicy           `json:"policy"`
	Members   map[string]int      `json:"members_by_role" doc:"Members per organization role (counts only)."`
	MCPCalls  map[string]MCPCalls `json:"mcp_calls,omitempty" doc:"The organization's MCP tool calls per credential type (personal_token, service_token, oauth, stdio), from the audit log; counts only."`
	Sites     []SiteSummary       `json:"sites"`
	Totals    ConfigCounts        `json:"config_totals"`
	Truncated bool                `json:"truncated,omitempty" doc:"More websites and apps than reported (at most 200)."`
}

// Named is a configuration object by id and name.
type Named struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Webhook is an event webhook without its target.
type Webhook struct {
	ID      int64    `json:"id"`
	Events  []string `json:"events"`
	Enabled bool     `json:"enabled"`
}

// SiteConfig lists a site's configuration by id and name.
type SiteConfig struct {
	Goals            []Named   `json:"goals"`
	Funnels          []Named   `json:"funnels"`
	Segments         []Named   `json:"segments"`
	Dashboards       []Named   `json:"dashboards"`
	Alerts           []Named   `json:"alerts"`
	Webhooks         []Webhook `json:"webhooks"`
	CustomDimensions []Named   `json:"custom_dimensions"`
}

// PrivacyState is a site's privacy settings, read only (changes only in the UI, privacy_url). Excluded IP addresses
// and user agents are counted, not listed.
type PrivacyState struct {
	ConsentMode         string          `json:"consent_mode"`
	RetentionMonths     int             `json:"retention_months"`
	RespectDNT          bool            `json:"respect_dnt"`
	StoreIPNone         bool            `json:"store_ip_none"`
	LocationDetail      string          `json:"location_detail"`
	CrossDomain         bool            `json:"cross_domain_linking"`
	UserIDEnabled       bool            `json:"user_id_enabled"`
	AcceptWithoutKey    bool            `json:"accept_without_key"`
	RecordingSampleRate int             `json:"recording_sample_rate"`
	RecordingUnmaskText bool            `json:"recording_unmask_text"`
	ExcludedIPs         int             `json:"excluded_ips"`
	ExcludedUserAgents  int             `json:"excluded_user_agents"`
	ExcludedQueryParams []string        `json:"excluded_query_params"`
	AllowedHosts        []string        `json:"allowed_hosts"`
	ReferralExclusions  []string        `json:"referral_exclusions"`
	URLRules            []sites.URLRule `json:"url_rules"`
}

// KeyInfo is a publishable key without the key itself (shown once at creation, in the UI).
type KeyInfo struct {
	ID             int64      `json:"id"`
	Name           string     `json:"name"`
	Last4          string     `json:"last4"`
	AllowedOrigins []string   `json:"allowed_origins"`
	LastUsedAt     *time.Time `json:"last_used_at"`
}

// SiteStateOutput is the result of get_site_state.
type SiteStateOutput struct {
	Site     api.Site          `json:"site"`
	Privacy  *PrivacyState     `json:"privacy,omitempty"`
	Health   *Health           `json:"health,omitempty" doc:"Websites and apps."`
	Config   *SiteConfig       `json:"config,omitempty" doc:"Omitted without stats:read."`
	Keys     []KeyInfo         `json:"publishable_keys"`
	SiteURL  string            `json:"site_url"`
	Settings map[string]string `json:"settings_urls"`
}

const (
	getAccessDescription    = `Your effective rights over MCP: who you are (principal, credential, organization role, visitor data add-on), your token's scopes and site limit, the organization's MCP policy (mcp_enabled, mcp_scope_ceiling), the sites you can see with the tool permissions you hold on each, the tools you can call now, the tools a token with more scopes could call (step_up_tools), release tiers, result limits and your call limits with their current use. Call it first to plan; it never shows secrets or other people. Policies are changed by an owner in the UI only.`
	getOrgStateDescription  = `Overview of your organization in one call: the MCP policy, members per role (counts only), MCP tool calls per credential type in the last 24 hours and 7 days, and for each website and app you can see (at most 200; truncated says when there are more) a link to its reports, health (status receiving/quiet/no_data, last_event_at, visits/pageviews/events in the last 24 hours and 7 days, events the collector dropped in the last hour by reason) and configuration counts (goals, funnels, segments, dashboards, alerts, webhooks), plus totals. Use get_site_state for one site's details, get_digest for what changed.`
	getSiteStateDescription = `Everything about one website or app in one call: its settings (name, kind, domain, timezone, currency, features, tracking host, first/last event), privacy settings read only (consent mode, retention, Do Not Track, IP storage, location detail, excluded query parameters, allowed hosts, referral exclusions, URL rewrite rules; excluded IPs and user agents as counts), tracking health (as in get_org_state), its configuration by id and name (goals, funnels, segments, dashboards, alerts, webhooks, custom dimensions), the publishable keys without the key itself, and links into the adnek UI (site_url, settings_urls by settings page, each opening this site). Changes, privacy above all, are made by a person on those pages.`
)

// kindName names a principal kind.
func kindName(k authz.Kind) string {
	if k == authz.KindServiceAccount {
		return "service_account"
	}
	return "user"
}

func permStrings(ps []authz.Permission) []string {
	if ps == nil {
		return nil
	}
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

func mcpPolicy(p authz.Principal) MCPPolicy {
	pol := p.Policies[p.OrgID]
	return MCPPolicy{MCPEnabled: pol.MCPEnabled, Ceiling: append([]string{}, permStrings(pol.MCPScopeCeiling)...),
		DenyClasses: append([]string{}, pol.MCPDenyClasses...)}
}

// toolList is the registry and toolPerms its tools' permissions in a fixed order, set in init: get_access is in the
// registry itself (a package-level initializer would be a cycle).
var (
	toolList  []*ToolSpec
	toolPerms []authz.Permission
)

func init() {
	toolList = registry
	for _, s := range registry {
		if !slices.Contains(toolPerms, s.Perm) {
			toolPerms = append(toolPerms, s.Perm)
		}
	}
	slices.Sort(toolPerms)
}

func siteResource(s sites.Site) authz.Resource { return authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled) }

func (t tools) getAccess(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, AccessOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, AccessOutput{}, err
	}
	if d := authz.Decide(p, authz.OrgRead, authz.Org(p.OrgID)); !d.Allowed() {
		return nil, AccessOutput{}, denied(d, 0)
	}
	m := p.Grants.Orgs[p.OrgID]
	out := AccessOutput{Principal: kindName(p.Kind), Credential: string(p.Cred.Type), OrgID: p.OrgID, Role: string(m.Role),
		VisitorData: m.VisitorData, Scopes: permStrings(p.Cred.Scopes), SiteIDs: p.Cred.SiteIDs, OrgPerms: []string{},
		Sites: []AccessSite{}, Policy: mcpPolicy(p), Tools: []string{}, StepUp: []string{}, Tiers: []string{},
		Limits: AccessLimits{MaxRows: maxRows, Calls: limits.usage(p, time.Now())}, Restrictions: p.Cred.Restrictions}
	org := authz.Org(p.OrgID)
	for _, perm := range toolPerms {
		if authz.Decide(p, perm, org).Allowed() {
			out.OrgPerms = append(out.OrgPerms, string(perm))
		}
	}
	list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "get_access: list sites", "err", err)
		return nil, AccessOutput{}, errors.New("could not list sites")
	}
	rs := []authz.Resource{org}
	for _, s := range list {
		r := siteResource(s)
		if !authz.Decide(p, authz.SitesRead, r).Allowed() {
			continue
		}
		rs = append(rs, r)
		as := AccessSite{ID: s.ID, Name: s.Name, Kind: s.Kind, Permissions: []string{}}
		if g, ok := p.Grants.Sites[s.ID]; ok && g.OrgID == s.OrgID {
			as.SiteRole = string(g.Role)
		}
		for _, perm := range toolPerms {
			if perm != authz.OrgRead && authz.Decide(p, perm, r).Allowed() {
				as.Permissions = append(as.Permissions, string(perm))
			}
		}
		out.Sites = append(out.Sites, as)
	}
	for _, s := range toolList {
		if s.Offered != nil && !s.Offered(t.o) || offered(p, s) != nil { // restrictions.go
			continue
		}
		allowed, stepUp := false, false
		for _, r := range rs {
			for _, perm := range s.perms() {
				d := authz.Decide(p, perm, r)
				allowed = allowed || d.Allowed()
				stepUp = stepUp || d.Outcome == authz.InsufficientScope
			}
		}
		switch {
		case allowed:
			out.Tools = append(out.Tools, s.Name)
			if tier := "T" + strconv.Itoa(int(effectiveTier(s.Tier, p))); !slices.Contains(out.Tiers, tier) { // as p's calls run (writes.go)
				out.Tiers = append(out.Tiers, tier)
			}
		case stepUp:
			out.StepUp = append(out.StepUp, s.Name)
		}
	}
	slices.Sort(out.Tools)
	slices.Sort(out.StepUp)
	return nil, out, nil
}

// health reports a website's or app's tracking health; counts (last 24 hours, 7 days; from healthCounts) when given.
func (t tools) health(ctx context.Context, s sites.Site, counts *[2]Counts) Health {
	h := Health{Status: "no_data", Drops: t.drops(ctx, s.ID), LastEventAt: t.lastEvent(ctx, s)}
	if h.LastEventAt != nil {
		h.Status = "quiet"
		if time.Since(*h.LastEventAt) < 24*time.Hour {
			h.Status = "receiving"
		}
	}
	if counts != nil {
		h.Last24h, h.Last7d = &counts[0], &counts[1]
	}
	return h
}

// healthCounts are the visits, pageviews and events of the last 24 hours and 7 days of each of ss (websites and apps
// of one org, stats:read checked by the caller), from one hourly query per healthChunk sites, within p's MCP
// restrictions. A site whose query failed is missing. from is set when p's max_range_days cut the windows: where the
// counts start.
func (t tools) healthCounts(ctx context.Context, p authz.Principal, ss []sites.Site) (out map[uint32]*[2]Counts, from string) {
	now := time.Now().UTC()
	week, day := now.Add(-7*24*time.Hour).Truncate(time.Hour), now.Add(-24*time.Hour).Truncate(time.Hour)
	if since, clamped := clampSince(p, week, now); clamped {
		week, from = since, since.Format(time.RFC3339)
		if day.Before(since) {
			day = since
		}
	}
	out = make(map[uint32]*[2]Counts, len(ss))
	var mu sync.Mutex
	chunks := slices.Collect(slices.Chunk(ss, healthChunk))
	t.each(len(chunks), func(i int) {
		byID := map[string]*[2]Counts{} // the site column is the id as text
		scope := restrict(p, semantic.Scope{OrgID: chunks[i][0].OrgID})
		for _, s := range chunks[i] {
			scope.SiteIDs = append(scope.SiteIDs, s.ID)
			byID[strconv.FormatUint(uint64(s.ID), 10)] = &[2]Counts{}
		}
		res, err := t.hourlyScope(ctx, scope, week, nil, []string{"site"})
		if err != nil {
			slog.WarnContext(ctx, "site health", "sites", len(scope.SiteIDs), "err", err)
			return
		}
		for _, row := range res.Rows { // date, site, visits, pageviews, events
			if len(row) < 5 {
				continue
			}
			at, err := time.Parse(time.RFC3339, rowString(row, 0))
			c := byID[fmt.Sprint(row[1])]
			if err != nil || c == nil || at.Before(week) {
				continue
			}
			n := Counts{Visits: int64(num(row[2])), Pageviews: int64(num(row[3])), Events: int64(num(row[4]))}
			c[1].add(n)
			if !at.Before(day) {
				c[0].add(n)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		for _, s := range chunks[i] {
			out[s.ID] = byID[strconv.FormatUint(uint64(s.ID), 10)]
		}
	})
	return out, from
}

// lastEvent is when site received its latest event (nil: none, or no activity source).
func (t tools) lastEvent(ctx context.Context, s sites.Site) *time.Time {
	if t.activity == nil {
		return nil
	}
	m, err := t.activity(ctx, s.OrgID, s.ID)
	if err != nil || m[s.ID].LastEventAt.IsZero() {
		return nil
	}
	last := m[s.ID].LastEventAt
	return &last
}

func (c *Counts) add(o Counts) {
	c.Visits, c.Pageviews, c.Events = c.Visits+o.Visits, c.Pageviews+o.Pageviews, c.Events+o.Events
}

func rowString(row []any, i int) string {
	if i < len(row) {
		if s, ok := row[i].(string); ok {
			return s
		}
	}
	return ""
}

// hourly runs an hourly UTC query on one site from since's day to today within p's MCP restrictions: visits,
// pageviews and events after the date column, or metrics when given (by dims).
func (t tools) hourly(ctx context.Context, p authz.Principal, s sites.Site, since time.Time, metrics []string, dims []string, filters ...semantic.Filter) (*semantic.Result, error) {
	return t.hourlyScope(ctx, restrict(p, semantic.Scope{OrgID: s.OrgID, SiteIDs: []uint32{s.ID}}), since, metrics, dims, filters...)
}

// hourlyScope is hourly on the sites of scope (restricted by the caller).
func (t tools) hourlyScope(ctx context.Context, scope semantic.Scope, since time.Time, metrics []string, dims []string, filters ...semantic.Filter) (*semantic.Result, error) {
	if metrics == nil {
		metrics = []string{"visits", "pageviews", "events"}
	}
	return t.run(ctx, scope, semantic.Query{
		From: since.UTC().Format(time.DateOnly), To: time.Now().UTC().Format(time.DateOnly), Timezone: "UTC",
		Metrics: metrics, Dimensions: dims, Interval: "hour", Filters: filters, Limit: 10000}, "tracking health")
}

// drops are site's drop counts of the last hour (codes and counts).
func (t tools) drops(ctx context.Context, siteID uint32) Drops {
	d := Drops{Reasons: []api.DropCount{}}
	if t.o.Drops == nil {
		return d
	}
	m, err := t.o.Drops(siteID)
	if err != nil {
		slog.WarnContext(ctx, "site drops", "err", err)
		return d
	}
	d.Available = true
	d.Dropped, d.Reasons = api.SummarizeDrops(m)
	return d
}

// config lists site's configuration (stats:read, checked by the caller); a store that fails is logged and left empty.
func (t tools) config(ctx context.Context, p authz.Principal, s sites.Site) SiteConfig {
	c := SiteConfig{Goals: []Named{}, Funnels: []Named{}, Segments: []Named{}, Dashboards: []Named{}, Alerts: []Named{},
		Webhooks: []Webhook{}, CustomDimensions: []Named{}}
	warn := func(what string, err error) bool {
		if err != nil {
			slog.WarnContext(ctx, "site config: "+what, "site", s.ID, "err", err)
		}
		return err == nil
	}
	if t.o.Goals != nil {
		if gs, err := t.o.Goals.ListGoalsBySite(ctx, s.OrgID, s.ID); warn("goals", err) {
			for _, g := range gs {
				c.Goals = append(c.Goals, Named{g.ID, g.Name})
			}
		}
	}
	if t.o.Funnels != nil {
		if fs, err := t.o.Funnels.ListFunnelsBySite(ctx, s.OrgID, s.ID); warn("funnels", err) {
			for _, f := range fs {
				c.Funnels = append(c.Funnels, Named{f.ID, f.Name})
			}
		}
	}
	if t.o.Segments != nil {
		if ss, err := t.o.Segments.ListSegments(ctx, s.OrgID, s.ID, api.SegmentOwner(p)); warn("segments", err) {
			for _, sg := range ss {
				c.Segments = append(c.Segments, Named{sg.ID, sg.Name})
			}
		}
	}
	if t.o.Dashboards != nil {
		if ds, err := t.o.Dashboards.ListDashboards(ctx, s.OrgID, s.ID, api.SegmentOwner(p)); warn("dashboards", err) {
			for _, d := range ds {
				c.Dashboards = append(c.Dashboards, Named{d.ID, d.Name})
			}
		}
	}
	if t.o.Notify != nil {
		if as, err := t.o.Notify.ListAlerts(ctx, s.OrgID, s.ID); warn("alerts", err) {
			for _, a := range as {
				c.Alerts = append(c.Alerts, Named{a.ID, a.Name})
			}
		}
	}
	if t.o.State != nil {
		if ws, err := t.o.State.ListEventWebhooks(ctx, s.OrgID, s.ID); warn("webhooks", err) {
			for _, w := range ws {
				c.Webhooks = append(c.Webhooks, Webhook{w.ID, append([]string{}, w.Events...), w.Enabled})
			}
		}
	}
	if t.o.Dimensions != nil {
		if ds, err := t.o.Dimensions.ListCustomDimensions(ctx, s.OrgID, s.ID); warn("custom dimensions", err) {
			for _, d := range ds {
				c.CustomDimensions = append(c.CustomDimensions, Named{d.ID, d.Name})
			}
		}
	}
	return c
}

func (t tools) getOrgState(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, OrgStateOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, OrgStateOutput{}, err
	}
	if d := authz.Decide(p, authz.OrgRead, authz.Org(p.OrgID)); !d.Allowed() {
		return nil, OrgStateOutput{}, denied(d, 0)
	}
	out := OrgStateOutput{OrgID: p.OrgID, Policy: mcpPolicy(p), Members: map[string]int{}, Sites: []SiteSummary{}}
	if t.o.State != nil {
		ms, err := t.o.State.ListMembers(ctx, p.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "get_org_state: members", "err", err)
			return nil, OrgStateOutput{}, errors.New("could not count members")
		}
		for _, m := range ms {
			out.Members[string(m.Role)]++
		}
	}
	if t.o.State != nil {
		now := time.Now()
		if n, err := t.o.State.CountByCredential(ctx, p.OrgID, ToolCalledAction, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour)); err != nil {
			slog.WarnContext(ctx, "get_org_state: mcp calls", "err", err) // the overview stands without them
		} else {
			out.MCPCalls = map[string]MCPCalls{}
			for cred, c := range n {
				out.MCPCalls[cmp.Or(cred, "unknown")] = MCPCalls{Last24h: c[0], Last7d: c[1]}
			}
		}
	}
	list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
	if err != nil {
		slog.ErrorContext(ctx, "get_org_state: list sites", "err", err)
		return nil, OrgStateOutput{}, errors.New("could not list sites")
	}
	var visible, stats []sites.Site
	for _, s := range list {
		if s.Kind == sites.KindGroup || !authz.Decide(p, authz.SitesRead, siteResource(s)).Allowed() {
			continue
		}
		if len(visible) == maxStateSites {
			out.Truncated = true
			break
		}
		visible = append(visible, s)
		if authz.Decide(p, authz.StatsRead, siteResource(s)).Allowed() {
			stats = append(stats, s)
		}
	}
	counts, countsFrom := t.healthCounts(ctx, p, stats) // nil for sites without stats:read
	// Configuration counts in one query for all sites; nil without a state store (configuration omitted).
	var config map[uint32][]int64
	if t.o.State != nil && len(stats) > 0 {
		if config, err = t.o.State.SiteConfigCounts(ctx, p.OrgID, api.SegmentOwner(p)); err != nil {
			slog.WarnContext(ctx, "get_org_state: configuration counts", "err", err) // the overview stands without them
		}
	}
	if t.activity != nil {
		_, _ = t.activity(ctx, p.OrgID) // one load for every site's last_event_at, not one per worker
	}
	out.Sites = make([]SiteSummary, len(visible))
	t.each(len(visible), func(i int) {
		s := visible[i]
		sum := SiteSummary{ID: s.ID, Name: s.Name, Kind: cmp.Or(s.Kind, sites.KindWebsite), Domain: s.Domain, SiteURL: t.siteURL(s.ID),
			Health: t.health(ctx, s, counts[s.ID])}
		if counts[s.ID] != nil {
			sum.Health.CountsFrom = countsFrom
		}
		if n := config[s.ID]; len(n) == 6 && slices.ContainsFunc(stats, func(x sites.Site) bool { return x.ID == s.ID }) {
			sum.Config = &ConfigCounts{Goals: int(n[0]), Funnels: int(n[1]), Segments: int(n[2]), Dashboards: int(n[3]), Alerts: int(n[4]),
				Webhooks: int(n[5])}
		}
		out.Sites[i] = sum
	})
	for _, s := range out.Sites {
		if c := s.Config; c != nil {
			out.Totals.Goals += c.Goals
			out.Totals.Funnels += c.Funnels
			out.Totals.Segments += c.Segments
			out.Totals.Dashboards += c.Dashboards
			out.Totals.Alerts += c.Alerts
			out.Totals.Webhooks += c.Webhooks
		}
	}
	return nil, out, nil
}

// uiURL is a link into the adnek UI.
func (t tools) uiURL(path string) string { return strings.TrimRight(t.o.BaseURL, "/") + path }

// siteURL links to a site's reports in the UI.
func (t tools) siteURL(siteID uint32) string {
	return t.uiURL("/sites/" + strconv.FormatUint(uint64(siteID), 10))
}

// settingsURL links to a settings pane of a site: ?site= selects the site in the UI (web routes/_app.settings.$pane.tsx).
func (t tools) settingsURL(pane string, siteID uint32) string {
	return t.uiURL("/settings/" + pane + "?site=" + strconv.FormatUint(uint64(siteID), 10))
}

// settingsURLs are the settings pages of a site that the state tools point to (T3: changes only by a person).
func (t tools) settingsURLs(siteID uint32) map[string]string {
	out := map[string]string{}
	for _, pane := range []string{"general", "features", "tracking", "keys", "privacy", "goals", "dimensions", "alerts", "webhooks"} {
		out[pane] = t.settingsURL(pane, siteID)
	}
	return out
}

func privacyState(pr sites.Privacy) *PrivacyState {
	nonNil := func(s []string) []string { return append([]string{}, s...) }
	return &PrivacyState{ConsentMode: pr.ConsentMode, RetentionMonths: pr.RetentionMonths, RespectDNT: pr.RespectDNT,
		StoreIPNone: pr.StoreIPNone, LocationDetail: pr.LocationDetail, CrossDomain: pr.CrossDomain, UserIDEnabled: pr.UserIDEnabled,
		AcceptWithoutKey: pr.AcceptWithoutKey, RecordingSampleRate: pr.RecordingSampleRate, RecordingUnmaskText: pr.RecordingUnmaskText,
		ExcludedIPs: len(pr.ExcludedIPs), ExcludedUserAgents: len(pr.ExcludedUserAgents),
		ExcludedQueryParams: nonNil(pr.ExcludedQueryParams), AllowedHosts: nonNil(pr.AllowedHosts), ReferralExclusions: nonNil(pr.ReferralExclusions),
		URLRules: append([]sites.URLRule{}, pr.URLRules...)}
}

// keys lists the active publishable keys of a site (sites:read, as GET /sites/{id}/keys): metadata only.
func (t tools) keys(ctx context.Context, s sites.Site) ([]KeyInfo, error) {
	out := []KeyInfo{}
	if t.o.State == nil {
		return out, nil
	}
	ks, err := t.o.State.ListSiteKeys(ctx, s.OrgID, s.ID)
	if err != nil {
		slog.ErrorContext(ctx, "list site keys", "err", err)
		return nil, errors.New("could not list publishable keys")
	}
	for _, k := range ks {
		if k.RevokedAt == nil {
			out = append(out, KeyInfo{ID: k.ID, Name: k.Name, Last4: k.Last4, AllowedOrigins: append([]string{}, k.AllowedOrigins...),
				LastUsedAt: k.LastUsedAt})
		}
	}
	return out, nil
}

func (t tools) getSiteState(ctx context.Context, req *mcp.CallToolRequest, in SiteArg) (*mcp.CallToolResult, SiteStateOutput, error) {
	p, list, err := t.sites(ctx, req, authz.SitesRead, in.SiteID)
	if err != nil {
		return nil, SiteStateOutput{}, err
	}
	s := list[0]
	out := SiteStateOutput{Site: api.WithActivity(ctx, list, t.activity, s.OrgID)[0], Keys: []KeyInfo{},
		SiteURL: t.siteURL(s.ID), Settings: t.settingsURLs(s.ID)}
	if s.Kind != sites.KindGroup {
		if t.o.State != nil {
			pr, err := t.o.State.GetPrivacy(ctx, s.OrgID, s.ID)
			if err != nil {
				slog.ErrorContext(ctx, "get_site_state: privacy", "err", err)
				return nil, SiteStateOutput{}, errors.New("could not read the privacy settings")
			}
			out.Privacy = privacyState(pr)
		}
		var counts map[uint32]*[2]Counts
		var from string
		if authz.Decide(p, authz.StatsRead, siteResource(s)).Allowed() {
			counts, from = t.healthCounts(ctx, p, []sites.Site{s})
		}
		h := t.health(ctx, s, counts[s.ID])
		if counts[s.ID] != nil {
			h.CountsFrom = from
		}
		out.Health = &h
		if out.Keys, err = t.keys(ctx, s); err != nil {
			return nil, SiteStateOutput{}, err
		}
	}
	if authz.Decide(p, authz.StatsRead, siteResource(s)).Allowed() {
		c := t.config(ctx, p, s)
		out.Config = &c
	}
	return nil, out, nil
}
