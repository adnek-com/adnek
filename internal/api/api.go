// Package api is the REST API (/api/v1) built with huma; the OpenAPI 3.1 spec is generated from code.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
	"github.com/adnek-com/adnek/internal/sso"
)

// SiteStore lists sites; the org of a site always comes from the site.
type SiteStore interface {
	ListSitesByOrg(ctx context.Context, orgID uint32) ([]sites.Site, error)
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error) // unknown ids are left out
}

// ActivityStore reports when each of an org's sites received its first and latest event.
type ActivityStore interface {
	Activity(ctx context.Context, orgID uint32) (map[uint32]sites.Activity, error)
}

// NameStore resolves org display names; it returns an error for unknown ids.
type NameStore interface {
	OrgName(ctx context.Context, orgID uint32) (string, error)
}

// QueryRunner executes semantic queries.
type QueryRunner interface {
	Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error)
}

// Options are the API dependencies.
type Options struct {
	Sites    SiteStore
	Activity ActivityStore // cached per org for activityTTL; nil reports no activity
	Names    NameStore     // nil leaves org names empty
	Engine   QueryRunner
	Catalog  *semantic.Catalog
	Auth     *auth.Authenticator // nil: every authenticated operation answers 401 (OpenAPI generation)
	IAM      *iam.Service        // nil: user management endpoints answer 503
	Audit    *audit.Writer       // nil: nothing is audited
	Mail     mail.Sender         // nil or mail.Noop: no SMTP (invitation links are returned to the inviter)
	BaseURL  string              // ADNEK_BASE_URL, for links in emails and invitation URLs
	Version  string
	Realtime RealtimeSource  // nil: realtime endpoints answer 503
	Shutdown <-chan struct{} // closed when the server starts shutting down; ends /live streams
	Goals    GoalStore       // nil: goal endpoints answer 503
	// GoalsChanged is called with the org id after a goal write (drops the query engine's goal cache).
	GoalsChanged func(orgID uint32)
	// CalcMetrics stores calculated metrics (calcmetrics.go); nil: those endpoints answer 503. CalcChanged is called
	// with the org id after a write (drops the engine's cache).
	CalcMetrics CalcStore
	CalcChanged func(orgID uint32)
	// PropKeys lists the custom property keys of a site (semantic.Engine.PropKeys behind the query limit); nil:
	// listEventProps answers 503.
	PropKeys semantic.PropKeysFunc
	// PublicEngine runs the widgets of public dashboards under their own per-org limit (PublicQueriesPerOrg), apart
	// from members' queries; nil: Engine.
	PublicEngine QueryRunner
	Privacy      PrivacyStore // nil: privacy endpoints answer 503
	// SiteKeys keeps publishable keys (sitekeys.go); nil: those endpoints answer 503.
	SiteKeys SiteKeyStore
	// StoreEndpoints keeps the store notification endpoints of apps (storeendpoints.go); nil: those endpoints answer 503.
	StoreEndpoints StoreEndpointStore
	// Drops reads the collector's drop counts (collector.RecentDrops); nil: getSiteDrops answers available false.
	Drops DropsFunc
	// UserIDKey: the collector can pseudonymise user ids (a secret or pseudonym key is set), for getSiteDrops.
	UserIDKey   bool
	Preferences PreferenceStore  // nil: the preferences endpoints answer 503 (network.go)
	Tracking    TrackingStore    // nil: custom dimension and site search endpoints answer 503 (tracking.go)
	SiteWriter  SiteWriter       // nil: site create/update/delete answer 503
	SiteEvents  SiteEventDeleter // nil: deleting a site keeps its events
	// SitesChanged is called after a site is created, changed or deleted (refreshes the collector's site registry).
	SitesChanged func()
	OAuthGrants  OAuthGrantStore // nil: connected-apps endpoints answer 503
	AuditLog     AuditLog        // nil: audit log endpoints answer 503
	Segments     SegmentStore    // nil: segment endpoints answer 503
	// Transitions computes a page's previous/next steps (semantic.Engine.Transitions behind the query limit);
	// nil: getTransitions answers 503.
	Transitions semantic.TransitionsFunc
	// Orders lists a site's ecommerce orders (semantic.Engine.Orders behind the query limit); nil: listOrders answers 503.
	Orders semantic.OrdersFunc
	// Subscriptions computes a site's Subscriptions report (semantic.Engine.Subscriptions behind the query limit); nil:
	// getSubscriptions answers 503.
	Subscriptions semantic.SubscriptionsFunc
	// Forms and Media compute a website's forms and media reports (semantic.Engine behind the query limit; formsmedia.go);
	// nil: getForms and getMedia answer 503.
	Forms semantic.FormsFunc
	Media semantic.MediaFunc
	// Exception reads an exception group of a site (semantic.Engine.Exception behind the query limit); nil:
	// getException and setErrorGroupState answer 503.
	Exception semantic.ExceptionFunc
	// ErrorGroups lists a site's error groups (semantic.Engine.ErrorGroups behind the query limit), ErrorStates stores
	// their triage states (errorgroups.go); nil: listErrorGroups or setErrorGroupState answer 503.
	ErrorGroups semantic.ErrorGroupsFunc
	ErrorStates ErrorStateStore
	// Bots and AITraffic compute a website's Bots and AI traffic reports (semantic.Engine.Bots, AITraffic behind the
	// query limit; bots.go); nil: getBots and getAITraffic answer 503.
	Bots      semantic.BotsFunc
	AITraffic semantic.AITrafficFunc
	// Orgs creates, renames and deletes organizations (orgs_manage.go); nil: those endpoints answer 503.
	Orgs OrgStore
	// ResourceOrgs resolves the org of a resource addressed by id in the path, before it is read (row-level security
	// scope of browser sessions); nil: such requests are scoped only once an authorization allowed them.
	ResourceOrgs ResourceOrgStore
	// AllowOrgCreate (ADNEK_ALLOW_ORG_CREATE): every signed-in user may create organizations; else instance admins only.
	AllowOrgCreate bool
	// Tracking hosts (tracking_host.go, docs/tracking/multi-domain.md): the admin hosts a tracking host must not be
	// (config.Config.AdminHostnames), the instance id /healthz echoes and the key that signs the check's request for
	// it (auth.InstanceProbe; nil: none), ADNEK_PUBLIC_IPS, and the probe of checkTrackingHost (nil: production
	// defaults).
	AdminHosts       []string
	InstanceID       string
	InstanceProbeKey []byte
	PublicIPs        []netip.Addr
	HostProbe        *HostProbe
	// HostProofs keeps the tracking host claims (verifyTrackingHost); nil: verification answers 503.
	HostProofs HostProofStore
	// Visits serves the visits log and visitor profiles (visits.go); nil: those endpoints answer 503.
	Visits VisitLog
	// Recordings lists session recordings, RecordingPlayer streams their events to the web UI (recordings.go); nil:
	// those endpoints answer 503 / 404.
	Recordings      RecordingLog
	RecordingPlayer RecordingPlayer
	// AuditIDs pseudonymises visitor ids in audit rows; nil: visitor views are audited without a target.
	AuditIDs *audit.IDHasher
	// Funnels stores funnel definitions (funnels.go); RunFunnel computes them (semantic.Engine.Funnel behind the
	// query limit). nil: those endpoints answer 503.
	Funnels   FunnelStore
	RunFunnel semantic.FunnelFunc
	// RunFunnels computes the list headlines of many funnels in one query (semantic.Engine.FunnelBatch).
	RunFunnels semantic.FunnelBatchFunc
	// Notify runs alerts, scheduled reports and notification channels (notify.go); nil: those endpoints answer 503.
	Notify *notify.Service
	// Dashboards stores dashboards and their public share links (dashboards.go); nil: those endpoints answer 503.
	Dashboards DashboardStore
	// GDPR finds and exports data subjects, VisitDeleter erases them (gdpr.go); nil: those endpoints answer 503.
	GDPR         GDPRSource
	VisitDeleter VisitDeleter
	// CustomReports stores saved Explorer reports, annotations and groups (explore.go); nil: those endpoints answer
	// 503 and groups are not expanded.
	CustomReports ReportStore
	// SSO is single sign-on per organization (sso.go); nil (no ADNEK_SECRET_KEY): those endpoints answer 503.
	SSO *sso.Service
	// CrossSite keeps the organization setting cross-site visitors; Journeys computes a group's journeys (semantic.Engine
	// behind the query limit), both crosssite.go. nil: those parts answer 503 (getOrg leaves the setting at its zero value).
	CrossSite CrossSiteStore
	Journeys  semantic.JourneysFunc
	// RawEvents pages a site's stored events (semantic.Engine behind the query limit), Export keeps the org's data
	// export bucket (export.Service); both export.go. nil: those endpoints answer 503.
	RawEvents semantic.RawEventsFunc
	Export    ExportSettings
	// Retention computes cohort tables (semantic.Engine behind the query limit; retention.go); nil: getRetention answers 503.
	Retention semantic.RetentionFunc
	// Heatmap computes a page's heatmap (semantic.Engine behind the query limit; heatmap.go); nil: getHeatmap answers 503.
	Heatmap semantic.HeatmapFunc
	// Experiments computes the Experiments report (semantic.Engine behind the query limit; experiments.go); nil:
	// runExperiments answers 503.
	Experiments semantic.ExperimentsFunc
	// Paths computes page paths (semantic.Engine behind the query limit; paths.go); nil: getPaths answers 503.
	Paths semantic.PathsFunc
	// Attribution credits conversions across visits (semantic.Engine behind the query limit); ChannelRules keeps each
	// org's custom channel rules, ChannelRulesChanged is called after a write (the engine forgets its cache). Both
	// attribution.go; nil: those endpoints answer 503.
	Attribution         semantic.AttributionFunc
	ChannelRules        ChannelRuleStore
	ChannelRulesChanged func(orgID uint32)
	// Approvals keeps MCP approvals and agent proposals, Requesters loads the rights of the credential that asked
	// (approvals.go); nil: those endpoints answer 503.
	Approvals  ApprovalStore
	Requesters RequesterLoader
	// EmbedProfiles keeps embed profiles, EmbedKey signs embed tokens (derived from ADNEK_SECRET_KEY; embed.go). nil:
	// the profile endpoints answer 503; without a key minting does.
	EmbedProfiles EmbedProfileStore
	EmbedKey      []byte
	// Replan plans an approved MCP change again when it is approved (mcpserver.Replanner): run is the approver with
	// the requester as Agent. Errors wrapping approval.ErrStale: the change no longer plans (it is marked stale); other
	// errors: the requester's restrictions rule it out now. nil: approving changes answers 503.
	Replan func(ctx context.Context, run authz.Principal, c approval.Change) (approval.Change, error)
	// LegacyServerProps reports whether the sites have events with the custom property key from before the collector
	// accepted srv_ properties only with an ingest token (embed.go warns about them); nil: no warning.
	LegacyServerProps func(ctx context.Context, orgID uint32, siteIDs []uint32, key string) (bool, error)
}

// activityTTL bounds how stale first/last event times in site listings may be.
const activityTTL = time.Minute

// Org is an organization.
type Org struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
}

// Site is a site with the times of its first and latest event (null until data arrives).
type Site struct {
	sites.Site
	FirstEventAt *time.Time `json:"first_event_at" doc:"Time of the first received event; null if none yet"`
	LastEventAt  *time.Time `json:"last_event_at" doc:"Time of the latest received event; null if none yet"`
	Features     []string   `json:"features" nullable:"false" doc:"Features that are on: ecommerce, funnels, behavior (transitions, engagement), performance (Web Vitals), internal_search (searches on the website or in the app), content (content tracking), forms (form analytics), media (media analytics), heatmaps (click, move and scroll heatmaps), insights, app (App reports: versions, installs, crashes), subscriptions, recordings (session recordings). Off features are hidden in the UI and left out of the snippet; their data is still collected and stays queryable."`
	// Snippet is set by getSite only (snippet.go).
	Snippet string `json:"snippet,omitempty" doc:"getSite only: the tracking snippet of the site, built from its consent mode, features, tracking host, allowed hosts and cross-site visitors (docs/tracking/README.md); for apps the Flutter SDK setup. Every place that shows the snippet uses this one. Empty for groups and in listings."`
}

// SiteOutput is the response of getSite.
type SiteOutput struct {
	Body Site
}

// SiteInput is the request of getSite.
type SiteInput struct {
	ID uint32 `path:"id" doc:"The website, app or group (site id)"`
}

// CatalogOutput is the response of getCatalog.
type CatalogOutput struct {
	Body struct {
		Metrics    []semantic.Metric    `json:"metrics" nullable:"false"`
		Dimensions []semantic.Dimension `json:"dimensions" nullable:"false"`
		// Calculated is set with org_id: that org's calculated metrics (calc:<id>), apart from the built-in metrics.
		Calculated []semantic.Metric `json:"calculated,omitempty" doc:"With org_id: the organization's calculated metrics (ids calc:<id>)."`
	}
}

// CatalogInput is the request of getCatalog.
type CatalogInput struct {
	OrgID uint32 `query:"org_id" doc:"Optional organization id: also list its calculated metrics and describe its custom channel rules under custom_channel (needs org:read)."`
}

// SitesOutput is the response of listSites.
type SitesOutput struct {
	Body struct {
		Sites []Site `json:"sites" nullable:"false"`
	}
}

// QueryInput is the request of runQuery.
type QueryInput struct {
	Body semantic.Query
}

// QueryOutput is the response of runQuery.
type QueryOutput struct {
	Body *semantic.Result
}

// handlers carries the options and the rate limiters (§5.6; shared through Valkey when configured).
type handlers struct {
	o           Options
	activity    sites.ActivityFunc
	invites     *iam.Limiter // invitations per org: 50 / day
	forgotEmail *iam.Limiter // reset and verification emails per address: 3 / hour
	forgotIP    *iam.Limiter // ... per client IP: 20 / hour
	resends     *iam.Limiter // invitation resends per invitation: 3 / hour (and they count as invitations)
	chains      chainChecks  // audit hash-chain checks, cached per chain (audit.go)
	hostProofs  *iam.Limiter // DNS lookups of verifyTrackingHost per org: verifyPerMinute / minute
	self        http.Handler // the mux the API is registered on: approved MCP changes are dispatched into it (dispatch.go)
}

// Permission documentation values of x-adnek-permission besides real permissions (§4.4).
const (
	permPublic        = "public"        // auth endpoints and invitation links: no credential needed
	permAccount       = "account"       // the caller's own account (/me); session only unless noted
	permAuthenticated = "authenticated" // any valid credential
)

// op declares an operation's permission (x-adnek-permission) and security requirements (§6.7). sessionOnly
// operations list only the session scheme; public ones none and run without a principal.
func op(o huma.Operation, perm string, sessionOnly bool) huma.Operation {
	if o.Extensions == nil {
		o.Extensions = map[string]any{}
	}
	o.Extensions["x-adnek-permission"] = perm
	switch {
	case perm == permPublic:
		o.Metadata = map[string]any{"auth": "optional"}
	case sessionOnly:
		o.Security = []map[string][]string{{"session": {}}}
	case perm == permAccount || perm == permAuthenticated:
		o.Security = []map[string][]string{{"session": {}}, {"bearer": {}}}
	default:
		o.Security = []map[string][]string{{"session": {}}, {"bearer": {perm}}}
	}
	return o
}

// Register mounts the API on mux: spec at GET /api/openapi.json, docs at GET /api/docs, endpoints under /api/v1.
func Register(mux *http.ServeMux, o Options) huma.API {
	if o.Catalog == nil {
		o.Catalog = semantic.DefaultCatalog()
	}
	h := &handlers{
		o:           o,
		invites:     iam.NewLimiter("invites", 50, 24*time.Hour),
		forgotEmail: iam.NewLimiter("forgot_email", 3, time.Hour),
		forgotIP:    iam.NewLimiter("forgot_ip", 20, time.Hour),
		resends:     iam.NewLimiter("resends", 3, time.Hour),
		hostProofs:  iam.NewLimiter("host_proofs", verifyPerMinute, time.Minute),
		self:        mux,
	}
	if o.Activity != nil {
		h.activity = sites.NewActivityCache(o.Activity.Activity, activityTTL).Activity
	}

	cfg := huma.DefaultConfig("adnek API", o.Version)
	cfg.Info.Description = "Query and manage adnek web analytics. Authenticate with `Authorization: Bearer adkp_…` " +
		"(personal token) or `adks_…` (service token); the web UI uses the `__Host-adnek_session` cookie. " +
		"Legacy `adk_…` tokens keep working until v1.0 and are answered with `Deprecation` and `Sunset` headers."
	cfg.OpenAPIPath = "/api/openapi"
	cfg.DocsPath = "/api/docs"
	// No $schema links / schema routes: keep response bodies exactly as documented.
	cfg.SchemasPath = ""
	cfg.CreateHooks = nil
	cfg.Transformers = []huma.Transformer{h.localizeErrors} // i18n.go: German error texts
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"session": {Type: "apiKey", In: "cookie", Name: auth.CookieName, Description: "Browser session (web UI)"},
		"bearer":  {Type: "http", Scheme: "bearer", Description: "Personal or service token (adkp_…, adks_…; legacy adk_… until v1.0)"},
	}
	api := humago.New(mux, cfg)
	api.UseMiddleware(h.authMiddleware())

	huma.Register(api, op(huma.Operation{
		OperationID: "getCatalog", Method: http.MethodGet, Path: "/api/v1/catalog",
		Summary: "Metric and dimension catalog", Tags: []string{"query"},
	}, permAuthenticated, false), func(ctx context.Context, in *CatalogInput) (*CatalogOutput, error) {
		out := &CatalogOutput{}
		out.Body.Metrics, out.Body.Dimensions = o.Catalog.Metrics(), o.Catalog.DimensionsFor(h.visitorAnywhere(ctx))
		if in.OrgID != 0 && o.CalcMetrics != nil {
			if _, err := h.require(ctx, authz.OrgRead, authz.Org(in.OrgID)); err != nil {
				return nil, err
			}
			list, err := o.CalcMetrics.ListCalculatedMetrics(ctx, in.OrgID)
			if err != nil {
				return nil, calcError(ctx, err)
			}
			out.Body.Calculated = semantic.CalculatedMetrics(list)
		}
		if in.OrgID != 0 && o.ChannelRules != nil { // custom_channel lists the org's rules (attribution.go)
			if _, err := h.require(ctx, authz.OrgRead, authz.Org(in.OrgID)); err != nil {
				return nil, err
			}
			rules, err := o.ChannelRules.ChannelRules(ctx, in.OrgID)
			if err != nil {
				slog.ErrorContext(ctx, "channel rules", "err", err)
				return nil, huma.Error500InternalServerError("could not load the channel rules")
			}
			out.Body.Dimensions = semantic.ChannelRulesDimensions(out.Body.Dimensions, rules)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "listSites", Method: http.MethodGet, Path: "/api/v1/sites",
		Summary: "List the sites you can read", Description: "Sites of the token's organization, or of every organization of a signed-in user, that the caller may read.",
		Tags: []string{"sites"},
	}, string(authz.SitesRead), false), func(ctx context.Context, _ *struct{}) (*SitesOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		out := &SitesOutput{}
		out.Body.Sites = []Site{}
		orgs := readableOrgs(p)
		slices.Sort(orgs)
		for _, orgID := range orgs {
			ctx := authz.WithTenant(ctx, orgID) // one org at a time (row-level security)
			readable, err := ReadableSites(ctx, o.Sites, o.CustomReports, p, orgID)
			if err != nil {
				slog.ErrorContext(ctx, "list sites", "err", err)
				return nil, huma.Error500InternalServerError("could not list sites")
			}
			if len(readable) > 0 {
				h.touchOrg(ctx, p, orgID)
				out.Body.Sites = append(out.Body.Sites, WithActivity(ctx, readable, h.activity, orgID)...)
			}
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getSite", Method: http.MethodGet, Path: "/api/v1/sites/{id}",
		Summary: "Get a site", Tags: []string{"sites"},
	}, string(authz.SitesRead), false), func(ctx context.Context, in *SiteInput) (*SiteOutput, error) {
		p, s, err := h.site(ctx, authz.SitesRead, in.ID)
		if err != nil {
			return nil, err
		}
		list := h.withGroups(ctx, p, s.OrgID, []sites.Site{s}) // explore.go
		if len(list) == 0 {
			return nil, errNotFound("site")
		}
		out := &SiteOutput{Body: WithActivity(ctx, list, h.activity, s.OrgID)[0]}
		if out.Body.Kind != sites.KindGroup {
			out.Body.Snippet = h.snippet(ctx, s)
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "runQuery", Method: http.MethodPost, Path: "/api/v1/query",
		Summary: "Run a semantic query",
		Description: "Metrics sliced by dimensions for the given sites and period. See getCatalog for available ids. All sites must belong to one organization. " +
			"compare_from/compare_to add the same query for a comparison period as comparison (one query-limit slot).",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *QueryInput) (*QueryOutput, error) {
		scope, err := h.querySites(ctx, in.Body.SiteIDs)
		if err != nil {
			return nil, err
		}
		in.Body.SiteIDs = scope.SiteIDs // groups expanded to their members (explore.go)
		res, err := o.Engine.Run(ctx, scope, in.Body)
		if err != nil {
			return nil, queryError(ctx, err, "query failed")
		}
		if o.Catalog.VisitorLevel(in.Body) { // every visitor-data access is audited
			h.audit(ctx, audit.Event{OrgID: scope.OrgID, Action: "visits.read", TargetType: "query",
				Details: map[string]any{"site_ids": scope.SiteIDs, "dimensions": in.Body.Dimensions}})
		}
		return &QueryOutput{Body: res}, nil
	})

	registerRealtime(api, h)
	registerTransitions(api, h)
	registerNetwork(api, h) // network.go: site network, domain check, preferences
	registerEcommerce(api, h)
	registerApps(api, h)
	registerErrorGroups(api, h)
	registerGoals(api, h)
	registerCalcMetrics(api, h) // calcmetrics.go: calculated metrics, event-props
	registerFunnels(api, h)
	registerPrivacy(api, h)
	registerSiteKeys(api, h)
	registerStoreEndpoints(api, h)
	registerIngest(api)
	registerDrops(api, h)
	registerTracking(api, h)
	registerGDPR(api, h)
	registerAuth(api, h)
	registerAccount(api, h)
	registerOAuthGrants(api, h)
	registerOrgs(api, h)
	registerSiteWrites(api, h)
	registerTrackingHost(api, h)
	registerAudit(api, h)
	registerInstance(api, h)
	registerSegments(api, h)
	registerOrgManage(api, h)
	registerNotify(api, h)
	registerVisits(api, h)
	registerRecordings(api, h)
	registerExport(api, h) // export.go: raw events, data export to a bucket
	registerDashboards(api, h)
	registerDistribution(api, h)
	registerExplore(api, h)
	registerSSO(api, h)
	registerJourneys(api, h)    // crosssite.go
	registerAttribution(api, h) // attribution.go: attribution, custom channel rules
	registerRetention(api, h)
	registerHeatmap(api, h)
	registerExperiments(api, h)
	registerPaths(api, h)
	registerBots(api, h)       // bots.go: Bots, AI traffic
	registerFormsMedia(api, h) // formsmedia.go
	registerApprovals(api, h)  // approvals.go: MCP approvals and agent proposals
	registerEmbed(api, h)      // embed.go: embed profiles and embed tokens
	return api
}

// SiteLoader loads sites by id (the org of a site always comes from the site).
type SiteLoader interface {
	SitesByIDs(ctx context.Context, ids []uint32) ([]sites.Site, error)
}

// SiteRefusal is AuthorizeSites' refusal of one site: its id and the decision (NotFound for a site that does not exist).
type SiteRefusal struct {
	ID       uint32
	Decision authz.Decision
}

func (e *SiteRefusal) Error() string {
	return fmt.Sprintf("site %d refused: %s", e.ID, e.Decision.Reason)
}

// ErrMixedOrgs refuses sites of more than one organization in one request.
var ErrMixedOrgs = errors.New("site_ids must belong to one organization")

// ErrSiteCount refuses an empty site list or one longer than semantic.MaxSites, before the lookup and one
// authorization per id (API-9).
var ErrSiteCount = fmt.Errorf("site_ids must contain 1-%d sites", semantic.MaxSites)

// AuthorizeSites is the site-access rule REST (querySites) and MCP share: it loads ids and decides perm on each for p,
// in order, and returns the sites. Fewer than 1 or more than semantic.MaxSites ids are ErrSiteCount; a site that does
// not exist or that p may not use is a *SiteRefusal; sites of two orgs are ErrMixedOrgs, only once p may use all of
// them (§6.5, no enumeration); a load failure is returned wrapped. The transports map these to their own errors.
func AuthorizeSites(ctx context.Context, store SiteLoader, p authz.Principal, perm authz.Permission, ids []uint32) ([]sites.Site, error) {
	if len(ids) == 0 || len(ids) > semantic.MaxSites {
		return nil, ErrSiteCount
	}
	list, err := store.SitesByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("load sites: %w", err)
	}
	byID := make(map[uint32]sites.Site, len(list))
	for _, s := range list {
		byID[s.ID] = s
	}
	out := make([]sites.Site, 0, len(ids))
	mixed := false
	for _, id := range ids {
		s, ok := byID[id]
		if !ok {
			return nil, &SiteRefusal{ID: id, Decision: authz.Decision{Outcome: authz.NotFound, Perm: perm}}
		}
		if d := authz.Decide(p, perm, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)); !d.Allowed() {
			return nil, &SiteRefusal{ID: id, Decision: d}
		}
		mixed = mixed || (len(out) > 0 && out[0].OrgID != s.OrgID)
		out = append(out, s)
	}
	if mixed {
		return nil, ErrMixedOrgs
	}
	return out, nil
}

// querySites authorizes stats:read on every site of a query and returns the query scope: their
// org, the sites and whether the caller holds visits:read on all of them. Any site the caller cannot see is 404;
// sites of two orgs are 400 only when the caller can read all of them (§6.5, no enumeration).
func (h *handlers) querySites(ctx context.Context, ids []uint32) (semantic.Scope, error) {
	var scope semantic.Scope
	p, err := principal(ctx)
	if err != nil {
		return scope, err
	}
	list, err := AuthorizeSites(ctx, h.o.Sites, p, authz.StatsRead, ids)
	var refused *SiteRefusal
	switch {
	case errors.As(err, &refused) && refused.Decision.Outcome == authz.NotFound:
		return scope, errNotFound("site")
	case errors.As(err, &refused):
		return scope, decisionError(refused.Decision)
	case errors.Is(err, ErrSiteCount):
		return scope, huma.Error422UnprocessableEntity(err.Error())
	case errors.Is(err, ErrMixedOrgs):
		return scope, huma.Error400BadRequest(err.Error())
	case err != nil:
		slog.ErrorContext(ctx, "load sites", "err", err)
		return scope, huma.Error500InternalServerError("could not check site access")
	}
	var rs []authz.Resource
	for _, s := range list {
		scope.OrgID = s.OrgID
		scope.SiteIDs = append(scope.SiteIDs, s.ID)
		rs = append(rs, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled))
	}
	if scope.OrgID != 0 {
		authz.Scope(ctx, scope.OrgID) // row-level security: the request now reads this org
		h.touchOrg(ctx, p, scope.OrgID)
	}
	scope.VisitorLevel = authz.VisitorLevel(p, rs...)
	// Groups report on their members: stats:read on every member, aggregates only.
	expanded, isGroup, err := sites.ExpandGroups(ctx, h.o.CustomReports, h.o.Sites, list, func(m sites.Site) bool {
		return authz.Decide(p, authz.StatsRead, authz.Site(m.OrgID, m.ID, m.VisitorLogEnabled)).Allowed()
	})
	switch {
	case errors.Is(err, sites.ErrGroupMemberDenied):
		return scope, problem(http.StatusForbidden, authz.ReasonRole, err.Error())
	case err != nil:
		slog.ErrorContext(ctx, "expand groups", "err", err)
		return scope, huma.Error500InternalServerError("could not check site access")
	case isGroup:
		scope.SiteIDs, scope.VisitorLevel = nil, false
		for _, s := range expanded {
			scope.SiteIDs = append(scope.SiteIDs, s.ID)
		}
	}
	return scope, nil
}

// visitorAnywhere reports whether the caller holds visits:read on at least one site it can read (the catalog
// then lists visitor-level dimensions). Errors count as no.
func (h *handlers) visitorAnywhere(ctx context.Context) bool {
	p, err := principal(ctx)
	if err != nil {
		return false
	}
	for _, orgID := range readableOrgs(p) {
		// Only an org where the role or a site grant could allow visits:read needs its sites looked up; most
		// callers (no visitor-data add-on) need no query at all.
		could := authz.Decide(p, authz.VisitsRead, authz.Site(orgID, 0, true)).Allowed()
		for id, g := range p.Grants.Sites {
			could = could || (g.OrgID == orgID && authz.Decide(p, authz.VisitsRead, authz.Site(orgID, id, true)).Allowed())
		}
		if !could {
			continue
		}
		ctx := authz.WithTenant(ctx, orgID) // one org at a time (row-level security)
		list, err := h.o.Sites.ListSitesByOrg(ctx, orgID)
		if err != nil {
			return false
		}
		for _, s := range list {
			if authz.VisitorLevel(p, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)) {
				return true
			}
		}
	}
	return false
}

// WithActivity attaches first/last event times to list. Without activity (nil or failing) the times stay null:
// a ClickHouse outage must not break the site list the whole UI depends on.
func WithActivity(ctx context.Context, list []sites.Site, activity sites.ActivityFunc, orgID uint32) []Site {
	var act map[uint32]sites.Activity
	if activity != nil {
		ids := make([]uint32, 0, len(list)) // a site still waiting for its first event refreshes within 5 s (e2e D2)
		for _, s := range list {
			if s.SiteIDs != nil { // a group is never tracked: its members are asked for instead
				ids = append(ids, *s.SiteIDs...)
			} else {
				ids = append(ids, s.ID)
			}
		}
		var err error
		if act, err = activity(ctx, orgID, ids...); err != nil {
			slog.WarnContext(ctx, "site activity unavailable", "err", err)
		}
	}
	out := make([]Site, len(list))
	for i, s := range list {
		out[i].Site, out[i].Features = s, s.FeatureList()
		if a, ok := act[s.ID]; ok {
			out[i].FirstEventAt, out[i].LastEventAt = &a.FirstEventAt, &a.LastEventAt
		}
		if s.SiteIDs != nil { // a group's activity spans its members'
			out[i].FirstEventAt, out[i].LastEventAt = groupActivity(act, *s.SiteIDs)
		}
	}
	return out
}

// OpenAPISpec returns the OpenAPI 3.1 document as JSON without needing any dependencies.
func OpenAPISpec(version string) ([]byte, error) {
	return json.MarshalIndent(Register(http.NewServeMux(), Options{Version: version}).OpenAPI(), "", "  ")
}
