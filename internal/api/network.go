package api

import (
	"context"
	"log/slog"
	"net/http"
	"regexp"
	"slices"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Site network, the site-domain check and the navigation preferences.

// SiteNetworkInput is the request of getSiteNetwork.
type SiteNetworkInput struct {
	SiteIDs  []uint32 `query:"site_ids" required:"true" minItems:"1" maxItems:"100" doc:"The sites to show, comma-separated (one organization); a roll-up stands for its members. Other sites of the organization appear only together as site 0."`
	From     string   `query:"from" required:"true" doc:"First day, YYYY-MM-DD, inclusive."`
	To       string   `query:"to" required:"true" doc:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string   `query:"timezone" doc:"IANA time zone of the day boundaries; default UTC."`
}

// NetworkSiteNode is a node of the site network with its name.
type NetworkSiteNode struct {
	semantic.NetworkNode
	Name   string `json:"name" doc:"Site name; \"Other sites\" for site 0."`
	Domain string `json:"domain" doc:"Site domain; empty for site 0."`
}

// SiteNetworkOutput is the response of getSiteNetwork.
type SiteNetworkOutput struct {
	Body struct {
		Nodes []NetworkSiteNode      `json:"nodes" nullable:"false" doc:"The requested sites by visits, then site 0 when an edge leads to or from other sites."`
		Edges []semantic.NetworkEdge `json:"edges" nullable:"false" doc:"Traffic between the sites, largest first. Visits by referrer (the own_network channel of to), outlinks by target host."`
	}
}

// SiteNetwork runs the network queries for the authorized scope (shared with MCP get_site_network).
func SiteNetwork(ctx context.Context, run QueryRunner, store SiteStore, scope semantic.Scope, from, to, tz string) ([]NetworkSiteNode, []semantic.NetworkEdge, error) {
	q := semantic.NetworkQuery{SiteIDs: scope.SiteIDs, From: from, To: to, Timezone: tz}
	qs := semantic.NetworkQueries(q)
	visits, err := run.Run(ctx, scope, qs[0])
	if err != nil {
		return nil, nil, err
	}
	outlinks, err := run.Run(ctx, scope, qs[1])
	if err != nil {
		return nil, nil, err
	}
	n := semantic.BuildNetwork(q, visits, outlinks)
	list, err := store.SitesByIDs(ctx, scope.SiteIDs)
	if err != nil {
		return nil, nil, err
	}
	nodes := make([]NetworkSiteNode, len(n.Nodes))
	for i, nd := range n.Nodes {
		nodes[i] = NetworkSiteNode{NetworkNode: nd, Name: "Other sites"}
		if j := slices.IndexFunc(list, func(s sites.Site) bool { return s.ID == nd.SiteID }); j >= 0 && nd.SiteID != 0 {
			nodes[i].Name, nodes[i].Domain = list[j].Name, list[j].Domain
		}
	}
	return nodes, n.Edges, nil
}

// SiteDomainCheckInput is the request of checkSiteDomain.
type SiteDomainCheckInput struct {
	Domain string `query:"domain" required:"true" maxLength:"2048" doc:"The domain of a site you are about to add (a URL is reduced to its host)."`
	OrgID  uint32 `query:"org_id" doc:"Organization of the new site; optional with one organization."`
}

// SiteDomainCheckOutput is the response of checkSiteDomain.
type SiteDomainCheckOutput struct {
	Body struct {
		Domain   string `json:"domain" doc:"The normalised domain."`
		Relation string `json:"relation" enum:"none,same,subdomain,parent,sibling" doc:"How the domain relates to site: same (already its domain or an allowed host), subdomain (of its domain or a host), parent (its domain is a subdomain of this one), sibling (same registrable domain), none."`
		Site     *Site  `json:"site,omitempty" doc:"The related site you can read; absent with relation none."`
		// Covered: the related site already accepts events from the domain (its domain's subdomains always may).
		Covered bool `json:"covered" doc:"The related site already accepts events from this domain: adding its snippet there is enough, no new host needed."`
	}
}

// PreferencesBody are a user's server-side UI preferences.
type PreferencesBody struct {
	NavGroups map[string]bool `json:"nav_groups" nullable:"false" doc:"Open state of report navigation groups, keyed <profile>:<group>, e.g. shop:ecommerce."`
}

// PreferencesOutput is the response of getMyPreferences and updateMyPreferences.
type PreferencesOutput struct {
	Body PreferencesBody
}

// PreferencesInput is the request of updateMyPreferences: the given groups are merged into the stored ones.
type PreferencesInput struct {
	Body PreferencesBody
}

// PreferenceStore keeps per-user UI preferences (Postgres user_preferences).
type PreferenceStore interface {
	NavGroups(ctx context.Context, userID int64) (map[string]bool, error)
	SetNavGroups(ctx context.Context, userID int64, groups map[string]bool) error
}

// navGroupKeyRe: <profile>:<group>; bounded, so the stored object stays small.
var navGroupKeyRe = regexp.MustCompile(`^(website|shop|saas|landing|app):(traffic|behavior|conversions|ecommerce|explore|app)$`)

func registerNetwork(api huma.API, h *handlers) {
	o := h.o
	huma.Register(api, op(huma.Operation{
		OperationID: "getSiteNetwork", Method: http.MethodGet, Path: "/api/v1/site-network",
		Summary: "Traffic between your own sites",
		Description: "The site network: visits per site, visits that came from another site of the organization (by referrer; the " +
			"own_network channel), their conversions, and outlink clicks from one site to another. Hosts match a site's domain, " +
			"tracking host and allowed hosts with their subdomains (the most specific wins). Aggregated and consent-free. " +
			"Sites outside site_ids, or that you cannot read, appear only together as site 0 (\"Other sites\").",
		Tags: []string{"query"},
	}, string(authz.StatsRead), false), func(ctx context.Context, in *SiteNetworkInput) (*SiteNetworkOutput, error) {
		scope, err := h.querySites(ctx, in.SiteIDs) // stats:read on every site; roll-ups become their members
		if err != nil {
			return nil, err
		}
		nodes, edges, err := SiteNetwork(ctx, o.Engine, o.Sites, scope, in.From, in.To, in.Timezone)
		if err != nil {
			return nil, queryError(ctx, err)
		}
		out := &SiteNetworkOutput{}
		out.Body.Nodes, out.Body.Edges = nodes, edges
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "checkSiteDomain", Method: http.MethodGet, Path: "/api/v1/site-domain-check",
		Summary: "Find the existing site a new domain belongs with",
		Description: "Before adding a site: whether the domain is a subdomain of, a parent of, or shares the registrable domain " +
			"(public suffix list) with a site you can read. Same user journey? Add the domain as an allowed host of that site " +
			"(updatePrivacy) instead of creating a separate site.",
		Tags: []string{"sites"},
	}, string(authz.SitesCreate), false), func(ctx context.Context, in *SiteDomainCheckInput) (*SiteDomainCheckOutput, error) {
		p, err := principal(ctx)
		if err != nil {
			return nil, err
		}
		orgID := in.OrgID
		if orgID == 0 {
			orgs := readableOrgs(p)
			if len(orgs) != 1 {
				return nil, huma.Error422UnprocessableEntity("org_id is required when you belong to several organizations")
			}
			orgID = orgs[0]
		}
		if _, err := h.require(ctx, authz.SitesCreate, authz.Org(orgID)); err != nil {
			return nil, err
		}
		domain, err := sites.NormalizeDomain(in.Domain)
		if err != nil {
			return nil, huma.Error422UnprocessableEntity("domain is not a host name, e.g. shop.example.com")
		}
		list, err := o.Sites.ListSitesByOrg(ctx, orgID)
		if err != nil {
			slog.ErrorContext(ctx, "list sites", "err", err)
			return nil, huma.Error500InternalServerError("could not list sites")
		}
		var readable []sites.Site
		for _, s := range list {
			if !authz.Decide(p, authz.SitesRead, authz.Site(s.OrgID, s.ID, s.VisitorLogEnabled)).Allowed() {
				continue // never name a site the caller cannot read
			}
			// ponytail: one privacy read per readable site (allowed hosts); a list query when orgs have hundreds.
			if o.Privacy != nil {
				if pr, err := o.Privacy.GetPrivacy(ctx, s.OrgID, s.ID); err == nil {
					s.Privacy = &pr
				}
			}
			readable = append(readable, s)
		}
		out := &SiteDomainCheckOutput{}
		out.Body.Domain, out.Body.Relation = domain, "none"
		if s, rel, ok := sites.RelatedSite(domain, readable); ok {
			site := WithActivity(ctx, []sites.Site{s}, nil, orgID)[0]
			out.Body.Site, out.Body.Relation = &site, rel
			out.Body.Covered = rel == sites.RelationSameDomain || rel == sites.RelationSubdomain
		}
		return out, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "getMyPreferences", Method: http.MethodGet, Path: "/api/v1/me/preferences",
		Summary: "Your UI preferences", Description: "Preferences that follow you across browsers (open navigation groups).",
		Tags: []string{"account"},
	}, permAccount, true), func(ctx context.Context, _ *struct{}) (*PreferencesOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if o.Preferences == nil {
			return nil, huma.Error503ServiceUnavailable("preferences are not available")
		}
		g, err := o.Preferences.NavGroups(ctx, p.UserID)
		if err != nil {
			slog.ErrorContext(ctx, "preferences", "err", err)
			return nil, huma.Error500InternalServerError("could not load preferences")
		}
		return &PreferencesOutput{Body: PreferencesBody{NavGroups: g}}, nil
	})

	huma.Register(api, op(huma.Operation{
		OperationID: "updateMyPreferences", Method: http.MethodPatch, Path: "/api/v1/me/preferences",
		Summary: "Change your UI preferences", Description: "Merges the given navigation groups into the stored ones. " +
			"Not audited: cosmetic, per user, like the language.",
		Tags: []string{"account"},
	}, permAccount, true), func(ctx context.Context, in *PreferencesInput) (*PreferencesOutput, error) {
		p, _, err := account(ctx, authz.SessionOnly)
		if err != nil {
			return nil, err
		}
		if o.Preferences == nil {
			return nil, huma.Error503ServiceUnavailable("preferences are not available")
		}
		for k := range in.Body.NavGroups {
			if !navGroupKeyRe.MatchString(k) {
				return nil, huma.Error422UnprocessableEntity("nav_groups keys are <profile>:<group>, e.g. shop:ecommerce; unknown key " + k)
			}
		}
		if err := o.Preferences.SetNavGroups(ctx, p.UserID, in.Body.NavGroups); err != nil {
			slog.ErrorContext(ctx, "preferences", "err", err)
			return nil, huma.Error500InternalServerError("could not save preferences")
		}
		g, err := o.Preferences.NavGroups(ctx, p.UserID)
		if err != nil {
			return nil, huma.Error500InternalServerError("could not load preferences")
		}
		return &PreferencesOutput{Body: PreferencesBody{NavGroups: g}}, nil
	})
}
