package mcpserver

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// get_digest (MCP concept §7 "Berichte und Erkenntnisse", use case 3): what changed since a day across the caller's
// websites and apps, codes and counts only (§10 risk 1). New top pages and referrers come as their rank in a query
// the agent can repeat, plus a hash: an autonomous agent reads the visitor-sent values only through query, which marks
// them as untrusted.

// DigestInput is the argument of get_digest.
type DigestInput struct {
	Since   string   `json:"since,omitempty" jsonschema:"First day of the period, YYYY-MM-DD; default 7 days ago. The period ends yesterday (each site's timezone) and is compared with the same number of days right before it."`
	SiteIDs []uint32 `json:"site_ids,omitempty" jsonschema:"Websites, apps or groups (site_id from list_sites); default every website and app you can read (at most 50; truncated says when there are more)."`
}

// KPI is a metric over the period and the comparison period.
type KPI struct {
	Metric    string   `json:"metric"`
	Current   float64  `json:"current"`
	Previous  float64  `json:"previous"`
	ChangePct *float64 `json:"change_pct" doc:"null when previous is 0."`
}

// TopEntry is a value that entered a top 10: its rank in the drill-down query, never the value.
type TopEntry struct {
	Rank   int     `json:"rank" doc:"1-based row of the drill-down query."`
	Ref    string  `json:"ref" doc:"Short SHA-256 of the value: the same value has the same ref in every digest."`
	Visits float64 `json:"visits"`
}

// DigestErrorGroup is an error group that is new or came back in the period, by fingerprint (get_exception reads it).
type DigestErrorGroup struct {
	Fingerprint string `json:"fingerprint"`
	Source      string `json:"source" doc:"browser, server or app."`
	Events      uint64 `json:"events"`
	Unhandled   uint64 `json:"unhandled"`
	Visitors    uint64 `json:"visitors"`
	Regressed   bool   `json:"regressed" doc:"It had been resolved."`
}

// DigestSite is one site's digest.
type DigestSite struct {
	SiteID          uint32             `json:"site_id"`
	Name            string             `json:"name"`
	Kind            string             `json:"kind"`
	From            string             `json:"from"`
	To              string             `json:"to"`
	CompareFrom     string             `json:"compare_from"`
	CompareTo       string             `json:"compare_to"`
	KPIs            []KPI              `json:"kpis"`
	Anomalies       []Anomaly          `json:"anomalies"`
	NewErrorGroups  []DigestErrorGroup `json:"new_error_groups"`
	NewTopPages     []TopEntry         `json:"new_top_pages"`
	NewTopReferrers []TopEntry         `json:"new_top_referrers"`
	Error           string             `json:"error,omitempty" doc:"Why this site's digest is incomplete."`
}

// DigestOutput is the result of get_digest.
type DigestOutput struct {
	Since     string       `json:"since"`
	Sites     []DigestSite `json:"sites"`
	Truncated bool         `json:"truncated,omitempty"`
}

const getDigestDescription = `What changed since a day across your websites and apps, for a periodic review: per site the key figures (visitors, visits, pageviews, events, bounce_rate, conversions when it has goals) against the same number of days before, unusual days (as get_anomalies, visits and pageviews), error groups that are new or came back (fingerprint and counts; read them with get_exception), and pages and referrer hosts that entered the top 10 by visits. Codes and counts only, no page or referrer text: an entry's rank is its row in the drill-down query {"site_ids":[site_id],"from":from,"to":to,"metrics":["visits"],"dimensions":["page"],"sort":[{"field":"visits","desc":true},{"field":"page"}],"limit":10} (referrers: dimension referrer_host with the filter {"dimension":"referrer_host","op":"neq","values":[""]}); ref is a stable hash of the value. Follow up with explain_change on a KPI that moved.`

// maxDigestSites caps the sites of one digest (each costs about six queries, several sites at once: each).
const maxDigestSites = 50

func (t tools) getDigest(ctx context.Context, req *mcp.CallToolRequest, in DigestInput) (*mcp.CallToolResult, DigestOutput, error) {
	p, err := principal(req)
	if err != nil {
		return nil, DigestOutput{}, err
	}
	if in.Since != "" {
		if _, err := day(in.Since, "since"); err != nil {
			return nil, DigestOutput{}, err
		}
	}
	ids := in.SiteIDs
	out := DigestOutput{Sites: []DigestSite{}}
	if len(ids) == 0 {
		list, err := t.o.Sites.ListSitesByOrg(ctx, p.OrgID)
		if err != nil {
			slog.ErrorContext(ctx, "get_digest: list sites", "err", err)
			return nil, DigestOutput{}, unavailable("could not list sites")
		}
		for _, s := range list {
			if s.Kind != sites.KindGroup && authz.Decide(p, authz.StatsRead, siteResource(s)).Allowed() {
				ids = append(ids, s.ID)
			}
		}
	}
	if len(ids) > maxDigestSites {
		ids, out.Truncated = ids[:maxDigestSites], true
	}
	if len(ids) > 0 { // none: an org without readable sites gets an empty digest
		if _, _, err := t.sites(ctx, req, authz.StatsRead, ids...); err != nil {
			return nil, DigestOutput{}, err
		}
	}
	out.Sites = make([]DigestSite, len(ids))
	errs := make([]error, len(ids))
	t.each(len(ids), func(i int) { out.Sites[i], errs[i] = t.digestSite(ctx, req, ids[i], in.Since) })
	for i, err := range errs {
		if err != nil {
			if de := deniedError(""); errors.As(err, &de) {
				return nil, DigestOutput{}, err
			}
			out.Sites[i].Error = err.Error()
		}
		out.Since = cmp.Or(out.Since, in.Since, out.Sites[i].From)
	}
	return nil, out, nil
}

func (t tools) digestSite(ctx context.Context, req *mcp.CallToolRequest, id uint32, since string) (DigestSite, error) {
	_, s, scope, err := t.aggScope(ctx, req, id)
	if err != nil {
		return DigestSite{SiteID: id}, err
	}
	d := DigestSite{SiteID: s.ID, Name: s.Name, Kind: cmp.Or(s.Kind, sites.KindWebsite), KPIs: []KPI{}, Anomalies: []Anomaly{},
		NewErrorGroups: []DigestErrorGroup{}, NewTopPages: []TopEntry{}, NewTopReferrers: []TopEntry{}}
	to, err := day(yesterday(s.Timezone), "to")
	if err != nil {
		return d, err
	}
	from := to.AddDate(0, 0, -6)
	if since != "" {
		if from, err = day(since, "since"); err != nil {
			return d, err
		}
	}
	if from.After(to) || to.Sub(from) > 91*24*time.Hour {
		return d, fmt.Errorf("since must be a day from 92 days ago up to yesterday (%s)", to.Format(time.DateOnly))
	}
	n := int(to.Sub(from).Hours()/24) + 1
	d.From, d.To = from.Format(time.DateOnly), to.Format(time.DateOnly)
	d.CompareFrom, d.CompareTo = from.AddDate(0, 0, -n).Format(time.DateOnly), from.AddDate(0, 0, -1).Format(time.DateOnly)
	base := semantic.Query{From: d.From, To: d.To, Timezone: s.Timezone, CompareFrom: d.CompareFrom, CompareTo: d.CompareTo}

	metrics := []string{"visitors", "visits", "pageviews", "events", "bounce_rate"}
	if t.o.Goals != nil && s.Kind != sites.KindGroup {
		if gs, err := t.o.Goals.ListGoalsBySite(ctx, s.OrgID, s.ID); err == nil && len(gs) > 0 {
			metrics = append(metrics, "conversions")
		}
	}
	q := base
	q.Metrics, q.Totals, q.Limit = metrics, true, 1
	res, err := t.run(ctx, scope, q, "digest")
	if err != nil {
		return d, err
	}
	for _, m := range metrics {
		k := KPI{Metric: m, Current: num(res.Totals[m])}
		if res.Comparison != nil {
			k.Previous = num(res.Comparison.Totals[m])
		}
		if k.Previous != 0 {
			pct := (k.Current - k.Previous) / k.Previous * 100
			k.ChangePct = &pct
		}
		d.KPIs = append(d.KPIs, k)
	}

	if _, an, err := t.getAnomalies(ctx, req, AnomaliesInput{SiteID: id, From: d.From, To: d.To, Metrics: []string{"visits", "pageviews"}}); err == nil {
		d.Anomalies = an.Anomalies
	} else {
		return d, err
	}

	for _, top := range []struct {
		dim     string
		filters []semantic.Filter
		out     *[]TopEntry
	}{
		{"page", nil, &d.NewTopPages},
		{"referrer_host", []semantic.Filter{{Dimension: "referrer_host", Op: "neq", Values: []string{""}}}, &d.NewTopReferrers},
	} {
		q := base
		q.Metrics, q.Dimensions, q.Filters, q.Limit = []string{"visits"}, []string{top.dim}, top.filters, 10
		q.Sort = []semantic.Sort{{Field: "visits", Desc: true}, {Field: top.dim}}
		res, err := t.run(ctx, scope, q, "digest")
		if err != nil {
			return d, err
		}
		*top.out = newTop(res)
	}

	if t.o.ErrorGroups != nil && s.Kind != sites.KindGroup {
		loc := s.Location()
		start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
		end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
		gs, err := t.o.ErrorGroups(ctx, s.OrgID, s.ID, semantic.ErrorGroupQuery{From: start, To: end, Limit: 100})
		if err != nil {
			return d, groupsError(ctx, err, "reading the error groups")
		}
		for _, g := range gs {
			if g.New || g.Regressed {
				d.NewErrorGroups = append(d.NewErrorGroups, DigestErrorGroup{Fingerprint: g.Fingerprint, Source: g.Source,
					Events: g.Events, Unhandled: g.Unhandled, Visitors: g.Visitors, Regressed: g.Regressed})
			}
		}
	}
	return d, nil
}

// newTop lists the rows of a top-10 query (value, visits) that were not in its comparison's top 10, by rank.
func newTop(res *semantic.Result) []TopEntry {
	prev := map[string]float64{}
	if res.Comparison != nil {
		for _, row := range res.Comparison.Rows {
			if len(row) == 2 {
				prev[fmt.Sprint(row[0])] = num(row[1])
			}
		}
	}
	out := []TopEntry{}
	for i, row := range res.Rows {
		if len(row) != 2 {
			continue
		}
		v := fmt.Sprint(row[0])
		if _, ok := prev[v]; ok {
			continue
		}
		h := sha256.Sum256([]byte(v))
		out = append(out, TopEntry{Rank: i + 1, Ref: hex.EncodeToString(h[:6]), Visits: num(row[1])})
	}
	return slices.Clip(out)
}
