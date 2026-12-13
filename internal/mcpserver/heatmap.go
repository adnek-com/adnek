package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// get_heatmap: top clicked elements and scroll reach of a page (semantic.Engine.Heatmap), aggregates only.

// HeatmapInput is the argument of get_heatmap.
type HeatmapInput struct {
	SiteID   uint32 `json:"site_id" jsonschema:"The website (site_id from list_sites)."`
	URL      string `json:"url,omitempty" jsonschema:"Page URL without query, e.g. https://www.example.com/pricing (one of pages); empty: the page with the most page views."`
	Device   string `json:"device,omitempty" jsonschema:"desktop (default, viewport 1024 px and wider), tablet (768-1023 px) or mobile (below 768 px)."`
	From     string `json:"from" jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `json:"to" jsonschema:"Last day, YYYY-MM-DD, inclusive. Max range 366 days."`
	Timezone string `json:"timezone,omitempty" jsonschema:"IANA timezone for day boundaries, default the site's."`
}

// HeatmapResult is get_heatmap's answer: the heatmap without the overlay points.
type HeatmapResult struct {
	URL      string                    `json:"url"`
	Device   string                    `json:"device"`
	Views    uint64                    `json:"views"`
	Clicks   uint64                    `json:"clicks"`
	Pages    []semantic.HeatmapPage    `json:"pages"`
	Elements []semantic.HeatmapElement `json:"elements"`
	Scroll   []semantic.HeatmapReach   `json:"scroll"`
}

const heatmapDescription = `Heatmap of one page of a website: which elements visitors click and how far down they scroll, from the sampled page loads of the heatmaps feature (Settings › Features).

- site_id: from list_sites (websites only). url: a page URL without query, e.g. "https://www.example.com/pricing"; omit it to get the page with the most page views (pages lists the pages with data, use one of them).
- device: desktop (default, viewport 1024 px and wider), tablet (768-1023 px) or mobile (below 768 px).
- from / to: inclusive dates YYYY-MM-DD (max 366 days); timezone: IANA, default the site's.

Returns {url, device, views, clicks, pages:[{url, views, clicks}], elements:[{selector, clicks, share}], scroll:[{depth, views, share}]}.
views = page views with heatmap capture (a sample, not all pageviews: compare shares, not absolute numbers with other reports). elements: most-clicked elements by CSS selector (ids and tag positions, e.g. "#pricing>div:nth-of-type(2)>a"), share = of all clicks on the page. scroll: per depth 10..100 (% of the page height) the share of page views that saw it; 100 = reached the bottom. Empty pages = the feature is off or no data in the range.` + untrustedNote

func (t tools) addHeatmap(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Heatmap == nil {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{
		Name: "get_heatmap", Title: "Heatmap of a page", Annotations: ann, Description: heatmapDescription,
	}, t.getHeatmap)
}

func (t tools) getHeatmap(ctx context.Context, req *mcp.CallToolRequest, in HeatmapInput) (*mcp.CallToolResult, HeatmapResult, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, HeatmapResult{}, err
	}
	s := list[0]
	if s.Kind != sites.KindWebsite && s.Kind != "" {
		return nil, HeatmapResult{}, errors.New("heatmaps are recorded per website; pick a website from list_sites")
	}
	// type scroll: no overlay points for a model.
	q := semantic.HeatmapQuery{URL: in.URL, Device: in.Device, Type: "scroll", From: in.From, To: in.To, Timezone: in.Timezone}
	if q.Timezone == "" {
		q.Timezone = s.Timezone
	}
	res, err := t.o.Heatmap(ctx, s.OrgID, s.ID, q)
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return nil, HeatmapResult{}, err
	case errors.Is(err, context.DeadlineExceeded):
		return nil, HeatmapResult{}, errors.New("query timed out; narrow the date range")
	case err != nil:
		slog.ErrorContext(ctx, "heatmap", "err", err)
		return nil, HeatmapResult{}, errors.New("heatmap failed")
	}
	out := HeatmapResult{URL: clean(res.URL), Device: res.Device, Views: res.Views, Clicks: res.Clicks,
		Pages: make([]semantic.HeatmapPage, len(res.Pages)), Elements: make([]semantic.HeatmapElement, len(res.Elements)), Scroll: res.Scroll}
	for i, p := range res.Pages {
		p.URL = clean(p.URL)
		out.Pages[i] = p
	}
	for i, e := range res.Elements {
		e.Selector = clean(e.Selector)
		out.Elements[i] = e
	}
	tr, err := untrustedResult(out, []string{"url", "pages", "elements"})
	return tr, out, err
}
