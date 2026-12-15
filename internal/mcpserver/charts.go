package mcpserver

import (
	"cmp"
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/chart"
	"github.com/adnek-com/adnek/internal/semantic"
)

// render_chart (MCP concept §11 P4): a query drawn as a chart on the server (internal/chart: SVG and PNG, the web UI's
// chart style, no headless browser). The query runs exactly as query runs it (runQuery: sites, data classes, longest
// period, row filter, visitor level, groups, audit), so the tool is EmbedOK. Labels from visitor data are drawn as
// text only, cleaned and capped; the SVG text and the data sit in the marked untrusted block. The result links the
// interactive chart app (apps.go: ui://adnek/chart).

// maxChartRows is how many result rows a chart draws (a table shows what fits).
const maxChartRows = 500

// ChartInput is the argument of render_chart: a query plus how to draw it.
type ChartInput struct {
	semantic.Query
	SegmentID int64  `json:"segment_id,omitempty" jsonschema:"Optional saved segment from list_segments; its filters are ANDed with filters."`
	Type      string `json:"type" jsonschema:"Chart type: line, area, bar, stacked_bar, pie, donut, table or kpi."`
	Width     int    `json:"width,omitempty" jsonschema:"Width in pixels, 240-1600; default 800."`
	Height    int    `json:"height,omitempty" jsonschema:"Height in pixels, 120-1200; default 400 (kpi 160)."`
	Theme     string `json:"theme,omitempty" jsonschema:"light (default) or dark."`
	Title     string `json:"title,omitempty" jsonschema:"Optional title drawn above the chart (max 120 characters)."`
	Format    string `json:"format,omitempty" jsonschema:"png, svg or both (default): the PNG as an image, the SVG as text."`
}

// ChartOutput is the structured result of render_chart.
type ChartOutput struct {
	Type      string          `json:"type"`
	Width     int             `json:"width"`
	Height    int             `json:"height"`
	Theme     string          `json:"theme"`
	Format    string          `json:"format"`
	Rows      int             `json:"rows" jsonschema:"Result rows drawn."`
	Truncated bool            `json:"truncated,omitempty" jsonschema:"The query had more rows than the chart draws (500): narrow it or lower limit."`
	Data      semantic.Result `json:"data" jsonschema:"The query result the chart shows (as query returns it), for the interactive chart app."`
}

const renderChartDescription = `Draw an analytics query as a chart image, rendered by adnek in its own chart style: line, area, bar, stacked_bar, pie, donut, table or kpi (key figures).

Takes the same query arguments as query (site_ids, from, to, metrics, dimensions, interval, filters, segment_id, sort, limit, totals, compare_from/compare_to) plus type, width, height (pixels), theme (light or dark), title and format (png, svg or both). The PNG comes as image content, the SVG as text; the data drawn is in structuredContent.data. Hosts that support MCP Apps show the interactive chart (ui://adnek/chart).

Shapes: a time series (interval, optionally one dimension: one series per value, the 7 largest plus Other) suits line, area, bar and stacked_bar; a comparison period is drawn dashed in line and area. A breakdown (dimensions, no interval) suits bar, pie and donut (first metric, 7 largest plus Other) and table. kpi shows each metric's total (ask totals, or no dimensions) and the change against compare_from/compare_to.
Example: {"site_ids":[1],"from":"2026-03-01","to":"2026-03-31","metrics":["visitors"],"interval":"day","type":"line"}` + untrustedNote

func (t tools) renderChart(ctx context.Context, req *mcp.CallToolRequest, in ChartInput) (*mcp.CallToolResult, ChartOutput, error) {
	o := chart.Options{Kind: chart.Kind(in.Type), Width: cmp.Or(in.Width, 800), Height: in.Height, Dark: in.Theme == "dark",
		Title: clean(in.Title)}
	if o.Height == 0 {
		o.Height = 400
		if o.Kind == chart.KPI {
			o.Height = 160
		}
	}
	format := cmp.Or(in.Format, "both")
	switch {
	case in.Theme != "" && in.Theme != "light" && in.Theme != "dark":
		return nil, ChartOutput{}, errors.New("theme must be light or dark")
	case format != "png" && format != "svg" && format != "both":
		return nil, ChartOutput{}, errors.New("format must be png, svg or both")
	case len([]rune(in.Title)) > 120:
		return nil, ChartOutput{}, errors.New("title: at most 120 characters")
	}
	if _, err := chart.SVG(o, chart.Data{}); err != nil { // type and size, before the query runs
		return nil, ChartOutput{}, errors.New(err.Error() + "; type is one of line, area, bar, stacked_bar, pie, donut, table, kpi")
	}
	q := in.Query
	q.Limit = min(cmp.Or(q.Limit, 100), maxChartRows) + 1 // one more: was it cut?
	q.Sort = stableSort(q)
	p, list, err := t.sites(ctx, req, authz.StatsRead, q.SiteIDs...)
	if err != nil {
		return nil, ChartOutput{}, err
	}
	res, untrusted, err := t.runQuery(ctx, p, list, q, in.SegmentID)
	if err != nil {
		return nil, ChartOutput{}, err
	}
	out := ChartOutput{Type: in.Type, Width: o.Width, Height: o.Height, Theme: cmp.Or(in.Theme, "light"), Format: format, Data: *res}
	if len(res.Rows) > q.Limit-1 {
		out.Data.Rows, out.Truncated = res.Rows[:q.Limit-1], true
	}
	if c := res.Comparison; c != nil && len(c.Rows) > q.Limit-1 {
		cc := *c
		cc.Rows = c.Rows[:q.Limit-1]
		out.Data.Comparison = &cc
	}
	out.Rows = len(out.Data.Rows)
	d := chart.FromResult(&out.Data, o.Kind, t.chartField)
	tr, err := untrustedResult(out, untrusted)
	if err != nil {
		return nil, ChartOutput{}, err
	}
	var content []mcp.Content
	if format != "svg" {
		b, err := chart.PNG(o, d)
		if err != nil {
			return nil, ChartOutput{}, err
		}
		content = append(content, &mcp.ImageContent{Data: b, MIMEType: "image/png"})
	}
	if format != "png" {
		b, err := chart.SVG(o, d)
		if err != nil {
			return nil, ChartOutput{}, err
		}
		// The SVG escapes < and >, so no label can close the block.
		content = append(content, &mcp.TextContent{Text: UntrustedNotice + "\n" + untrustedOpen + "\n" + string(b) + untrustedClose})
	}
	tr.Content = append(content, tr.Content...) // then the marked data block
	return tr, out, nil
}

// chartField names a result column for charts: the catalog's metric and dimension names and units, goal and
// calculated metrics by their id.
func (t tools) chartField(id string) chart.Field {
	for _, m := range t.o.Catalog.Metrics() {
		if m.ID == id {
			return chart.Field{Name: m.Name, Unit: m.Unit, Good: m.GoodDirection}
		}
	}
	for _, d := range t.o.Catalog.Dimensions() {
		if d.ID == id {
			return chart.Field{Name: d.Name}
		}
	}
	f := chart.Field{Name: id, Unit: semantic.UnitCount}
	switch {
	case strings.HasSuffix(id, "_rate"):
		f.Unit = semantic.UnitPercent
	case strings.HasSuffix(id, ":revenue"):
		f.Unit = semantic.UnitCurrency
	}
	return f
}
