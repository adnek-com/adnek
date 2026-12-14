package semantic

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/sites"
)

// Site network: which of an org's own sites a visit came from (its referrer) or an
// outlink went to. Aggregated and consent-free: it matches hosts, never visitors. Decided at query time, so it
// applies to past data and follows changes to the sites' domains and allowed hosts.
//
// Host rules: a host belongs to a site when it is the site's domain, its tracking host or one of its allowed hosts,
// or a subdomain of one of them ("www." is ignored on both sides). The most specific host wins: with sites
// example.com and blog.example.com, a referrer blog.example.com belongs to the second and shop.example.com to the
// first. Single-label hosts (localhost) and IP addresses never match.

// OrgSiteSource lists the sites of an org with their hosts (e.g. *sites.Registry, whose sites carry Privacy).
type OrgSiteSource interface {
	OrgSites(orgID uint32) []sites.Site
}

// UseNetwork turns on the own_websites channel and the own-website-traffic queries (NetworkQueries).
func (e *Engine) UseNetwork(n OrgSiteSource) { e.network = n }

// ChannelOwnWebsites is the query-time channel of visits referred by another website of the same organization;
// ChannelOtherWebsites the stored channel of other referrals (enrich.ChannelOtherWebsites).
const (
	ChannelOwnWebsites   = "own_websites"
	ChannelOtherWebsites = "other_websites"
)

// channelStored is the stored channel with the id visits recorded before 0.1.0 carry ("website") mapped to the
// current one. ponytail: maps at query time instead of rewriting ClickHouse (old workers still write "website" during
// the rollout); one release later rewrite events and visits with ALTER UPDATE and use the bare column again.
const channelStored = "if(channel = 'website', 'other_websites', channel)"

// channelAliases are the channel ids of 0.0.x; incoming filters may still use them (filterSQL rewrites them).
var channelAliases = map[string]string{"website": ChannelOtherWebsites, "own_network": ChannelOwnWebsites}

// Internal dimensions of the network queries; they resolve only in queries built by NetworkQueries, so the ids of
// sites the caller cannot read never show up in other results.
const (
	netSourceDim  = "network_source"  // the org site of the visit's referrer, "0" = none
	netOutlinkDim = "network_outlink" // the org site an outlink points to, "0" = none
)

// netHostRe is a normalised, dotted host name (safe to inline as a SQL string literal).
var netHostRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

type netHost struct {
	host string
	site uint32
}

// networkHosts lists the hosts of list, most specific (longest) first, ties by site id.
func networkHosts(list []sites.Site) []netHost {
	var out []netHost
	seen := map[string]bool{}
	for _, s := range slices.SortedFunc(slices.Values(list), func(a, b sites.Site) int { return cmp.Compare(a.ID, b.ID) }) {
		if s.Kind == sites.KindGroup {
			continue
		}
		hosts := []string{s.Domain, s.TrackingHost}
		if s.Privacy != nil {
			hosts = append(hosts, s.Privacy.AllowedHosts...)
		}
		for _, h := range hosts {
			h = strings.TrimPrefix(strings.ToLower(strings.TrimSuffix(h, ".")), "www.")
			if !netHostRe.MatchString(h) || seen[h] {
				continue
			}
			seen[h] = true
			out = append(out, netHost{h, s.ID})
		}
	}
	slices.SortStableFunc(out, func(a, b netHost) int { return cmp.Compare(len(b.host), len(a.host)) })
	return out
}

// siteOfHostSQL is a trusted UInt32 expression: the site whose host col (a host name expression) belongs to, else 0.
// ponytail: two string comparisons per host and row, evaluated for every row (ClickHouse does not short-circuit it):
// +0.5–1 s per 70M actions when channel is used. Resolve the referring site
// at ingest or use a ClickHouse dictionary if channel filters on very large sites get slow.
func siteOfHostSQL(col string, hosts []netHost) string {
	if len(hosts) == 0 {
		return "toUInt32(0)"
	}
	var b strings.Builder
	b.WriteString("multiIf(")
	for _, h := range hosts {
		fmt.Fprintf(&b, "%[1]s = '%[2]s' OR endsWith(%[1]s, '.%[2]s'), toUInt32(%[3]d), ", col, h.host, h.site)
	}
	b.WriteString("toUInt32(0))")
	return b.String()
}

// withNetwork returns a copy of c whose channel dimension tells own_websites from other_websites (and a referrer on the
// visit's own site from a referral), plus the internal network dimensions when internal is set.
func (c *Catalog) withNetwork(list []sites.Site, internal bool) *Catalog {
	hosts := networkHosts(list)
	cp := *c
	cp.netReferrer = siteOfHostSQL("referrer_host", hosts)
	cp.netOutlink = siteOfHostSQL("domainWithoutWWW(name)", hosts)
	cp.netInternal = internal
	return &cp
}

// networkDimension resolves channel and the internal network dimensions of a network-aware catalog.
func (c *Catalog) networkDimension(id string) (Dimension, bool) {
	if c.netReferrer == "" {
		return Dimension{}, false
	}
	switch {
	case id == "channel":
		d := c.dimByID[id]
		d.column = fmt.Sprintf("multiIf(channel NOT IN ('website', '%[3]s'), channel, (%[1]s) = 0, '%[3]s', (%[1]s) = site_id, 'direct', '%[2]s')",
			c.netReferrer, ChannelOwnWebsites, ChannelOtherWebsites)
		return d, true
	case id == netSourceDim && c.netInternal:
		return Dimension{ID: id, Type: "string", Sensitivity: SensitivityAggregate, Class: ClassAggregate, session: true, column: "toString(" + c.netReferrer + ")"}, true
	case id == netOutlinkDim && c.netInternal:
		return Dimension{ID: id, Type: "string", Sensitivity: SensitivityAggregate, Class: ClassAggregate, rows: "type = 'outlink'",
			column: "toString(if(type = 'outlink', " + c.netOutlink + ", toUInt32(0)))"}, true
	}
	return Dimension{}, false
}

// channelColumn is the channel expression of c (row level, over events or visits): network-aware after
// withNetwork, else the stored column. For the hand-written SQL of transitions and the visits log.
func (c *Catalog) channelColumn() string {
	d, _, _ := c.dimension("channel")
	return d.column
}

// catalogFor is the catalog of a query of org orgID: network-aware when UseNetwork was called.
func (e *Engine) catalogFor(orgID uint32, q Query) *Catalog {
	if e.network == nil {
		return e.cat
	}
	return e.cat.withNetwork(e.network.OrgSites(orgID), q.network)
}

// NetworkQuery asks for the flows between sites of one org.
type NetworkQuery struct {
	SiteIDs  []uint32 // the nodes; flows from or to other org sites are aggregated as site 0 ("other sites")
	From, To string   // YYYY-MM-DD, inclusive
	Timezone string
}

// NetworkQueries returns the two queries of a site network, to run with Engine.Run (behind the query limit):
// visits and conversions per site and referring org site, and outlinks per site and target org site.
func NetworkQueries(q NetworkQuery) [2]Query {
	base := Query{SiteIDs: q.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Limit: maxLimit, network: true}
	visits, outlinks := base, base
	visits.Metrics, visits.Dimensions = []string{"visits", goalConversions}, []string{"site", netSourceDim}
	outlinks.Metrics, outlinks.Dimensions = []string{"outlinks"}, []string{"site", netOutlinkDim}
	return [2]Query{visits, outlinks}
}

// NetworkNode is a site with its totals; site 0 stands for the org's other sites together.
type NetworkNode struct {
	SiteID      uint32 `json:"site_id" doc:"The website or app (site id); 0 = the other websites and apps of the organization together (not in the request or not readable)."`
	Visits      int64  `json:"visits" doc:"Visits of the site in the period; 0 for other sites."`
	Conversions int64  `json:"conversions" doc:"Visits that reached a goal; 0 for other sites."`
}

// NetworkEdge is the traffic from one site to another.
type NetworkEdge struct {
	From        uint32   `json:"from" doc:"Site the visitors came from (site 0 = other sites)."`
	To          uint32   `json:"to" doc:"Site they went to (site 0 = other sites)."`
	Visits      int64    `json:"visits" doc:"Visits on to whose referrer is a page of from."`
	Conversions int64    `json:"conversions" doc:"Of those visits, the ones that reached a goal on to."`
	Outlinks    int64    `json:"outlinks" doc:"Outlink clicks on from that point to to (outlink tracking)."`
	ClickRate   *float64 `json:"click_through_rate" doc:"visits divided by the visits of from, in percent (1 decimal); null when from is other sites or has no visits."`
}

// Network is a site network: nodes and the edges between them, largest first.
type Network struct {
	Nodes []NetworkNode `json:"nodes" nullable:"false"`
	Edges []NetworkEdge `json:"edges" nullable:"false"`
}

// BuildNetwork assembles the results of NetworkQueries (same order) for the nodes q.SiteIDs. Sources and targets
// outside the nodes become site 0, so the names and ids of sites the caller cannot read never appear; flows within
// one site (internal referrers) are left out.
func BuildNetwork(q NetworkQuery, visits, outlinks *Result) Network {
	in := func(id uint32) uint32 {
		if slices.Contains(q.SiteIDs, id) {
			return id
		}
		return 0
	}
	nodes := map[uint32]*NetworkNode{}
	for _, id := range q.SiteIDs {
		nodes[id] = &NetworkNode{SiteID: id}
	}
	type key struct{ from, to uint32 }
	edges := map[key]*NetworkEdge{}
	edge := func(k key) *NetworkEdge {
		if edges[k] == nil {
			edges[k] = &NetworkEdge{From: k.from, To: k.to}
		}
		return edges[k]
	}
	for _, r := range rows(visits) {
		site, src := uint32(num(r[0])), uint32(num(r[1])) //nolint:gosec // G115: UInt32 site id columns from ClickHouse
		n := nodes[site]
		if n == nil {
			continue
		}
		v, c := num(r[2]), num(r[3])
		n.Visits += v
		n.Conversions += c
		if src == 0 || src == site {
			continue
		}
		e := edge(key{in(src), site})
		e.Visits += v
		e.Conversions += c
	}
	for _, r := range rows(outlinks) {
		site, dst := uint32(num(r[0])), uint32(num(r[1])) //nolint:gosec // G115: UInt32 site id columns from ClickHouse
		if nodes[site] == nil || dst == 0 || dst == site {
			continue
		}
		edge(key{site, in(dst)}).Outlinks += num(r[2])
	}
	out := Network{Nodes: []NetworkNode{}, Edges: []NetworkEdge{}}
	for _, id := range q.SiteIDs {
		out.Nodes = append(out.Nodes, *nodes[id])
	}
	for _, e := range edges {
		if from := nodes[e.From]; from != nil && from.Visits > 0 && e.From != 0 {
			r := float64(e.Visits*1000/from.Visits) / 10
			e.ClickRate = &r
		}
		out.Edges = append(out.Edges, *e)
	}
	if slices.ContainsFunc(out.Edges, func(e NetworkEdge) bool { return e.From == 0 || e.To == 0 }) {
		out.Nodes = append(out.Nodes, NetworkNode{SiteID: 0})
	}
	slices.SortFunc(out.Nodes, func(a, b NetworkNode) int { return cmp.Compare(b.Visits, a.Visits) })
	slices.SortFunc(out.Edges, func(a, b NetworkEdge) int {
		return cmp.Or(cmp.Compare(b.Visits+b.Outlinks, a.Visits+a.Outlinks), cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To))
	})
	return out
}

func rows(r *Result) [][]any {
	if r == nil {
		return nil
	}
	return r.Rows
}

// num reads a result value (numbers arrive as integers or floats, dimension values as strings).
func num(v any) int64 {
	switch x := v.(type) {
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	case float64:
		return int64(x)
	case float32:
		return int64(x)
	case int64:
		return x
	case uint64:
		return int64(x) //nolint:gosec // G115: ClickHouse counts and ids, far below MaxInt64
	case int:
		return int64(x)
	case uint32:
		return int64(x)
	case int32:
		return int64(x)
	}
	return 0
}
