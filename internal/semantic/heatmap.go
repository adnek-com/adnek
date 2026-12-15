package semantic

import (
	"context"
	"fmt"
	"math"
	"slices"

	"github.com/adnek-com/adnek/internal/event"
)

// Heatmaps (docs/tracking/heatmaps.md): clicks, mouse moves and scroll reach of one page and device class, read from
// the heatmaps table (sampled page loads, no visitor data). Aggregates only.

// Heatmap limits.
const (
	heatmapMaxDays   = 366
	heatmapPages     = 50
	heatmapElements  = 50
	heatmapMaxPoints = 2000
)

// HeatmapQuery asks for the heatmap of one page.
type HeatmapQuery struct {
	URL      string `json:"url,omitempty" maxLength:"2048" doc:"Page URL without query, e.g. https://www.example.com/pricing (one of pages); empty: the page with the most page views." jsonschema:"Page URL without query, e.g. https://www.example.com/pricing (one of the pages a previous call returned); empty: the page with the most page views."`
	Device   string `json:"device,omitempty" enum:"desktop,tablet,mobile" doc:"Viewport width class: desktop (default, 1024 px and wider), tablet (768-1023 px) or mobile (below 768 px)." jsonschema:"desktop (default, viewport 1024 px and wider), tablet (768-1023 px) or mobile (below 768 px)."`
	Type     string `json:"type,omitempty" enum:"click,move,scroll" doc:"The points to return: click (default), move or scroll (no points; scroll reach is always returned)." jsonschema:"click (default), move or scroll."`
	From     string `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Max range 366 days." jsonschema:"Last day, YYYY-MM-DD, inclusive. Max range 366 days."`
	Timezone string `json:"timezone,omitempty" doc:"IANA timezone for day boundaries, default the site's." jsonschema:"IANA timezone for day boundaries, default the site's."`
}

// Heatmap is the heatmap of one page and device class.
type Heatmap struct {
	URL    string `json:"url" doc:"The page (empty when no page has heatmap data in the range)."`
	Device string `json:"device" enum:"desktop,tablet,mobile"`
	Type   string `json:"type" enum:"click,move,scroll"`
	// FrameOrigin is set by the REST API (not the semantic layer): the page's origin when its host is one of the site's
	// hosts now, the only origin the UI frames and sends the heatmap to.
	FrameOrigin string           `json:"frame_origin,omitempty" doc:"REST only: the origin of url when its host is the site's domain or an allowed host, e.g. https://www.example.com. The UI frames the page and sends it the heatmap only then (docs/tracking/heatmaps.md#security)."`
	Views       uint64           `json:"views" doc:"Page views of the page on this device class with heatmap capture (sampled page loads)."`
	Clicks      uint64           `json:"clicks" doc:"Clicks on the page on this device class."`
	Pages       []HeatmapPage    `json:"pages" nullable:"false" doc:"Pages with heatmap data in the range, all device classes, most page views first (max 50)."`
	Elements    []HeatmapElement `json:"elements" nullable:"false" doc:"Most-clicked elements by CSS selector, most clicks first (max 50)."`
	Scroll      []HeatmapReach   `json:"scroll" nullable:"false" doc:"Scroll reach: per 10 % of the page height the page views that saw it (100 %: the bottom)."`
	Points      []HeatmapPoint   `json:"points" nullable:"false" doc:"type click: click points (selector, position in the element, page position); move: mouse cells (page position); most frequent first (max 2000). Empty for scroll."`
}

// HeatmapPage is a page with heatmap data.
type HeatmapPage struct {
	URL    string `json:"url"`
	Views  uint64 `json:"views"`
	Clicks uint64 `json:"clicks"`
}

// HeatmapElement is an element and its clicks.
type HeatmapElement struct {
	Selector string  `json:"selector" doc:"CSS selector from ids and tag positions, e.g. #pricing>div:nth-of-type(2)>a."`
	Clicks   uint64  `json:"clicks"`
	Share    float64 `json:"share" doc:"clicks / all clicks of the page (0-1, 4 decimals)."`
}

// HeatmapReach is the share of page views that reached a depth.
type HeatmapReach struct {
	Depth int     `json:"depth" doc:"Percent of the page height: 10, 20 … 100."`
	Views uint64  `json:"views"`
	Share float64 `json:"share" doc:"views / all page views of the page (0-1, 4 decimals)."`
}

// HeatmapPoint is a click point or a mouse cell with its count.
type HeatmapPoint struct {
	Selector string `json:"selector,omitempty" doc:"Clicks: the element."`
	X        int    `json:"x,omitempty" doc:"Clicks: position in the element, % of its width."`
	Y        int    `json:"y,omitempty" doc:"Clicks: position in the element, % of its height."`
	PX       int    `json:"px" doc:"Page position: ‰ of the document width."`
	PY       int    `json:"py" doc:"Page position: CSS px from the top."`
	N        uint64 `json:"n"`
}

// HeatmapFunc computes a heatmap (Engine.Heatmap); querylimit wraps it.
type HeatmapFunc func(ctx context.Context, orgID, siteID uint32, q HeatmapQuery) (*Heatmap, error)

// heatmapDepths are the scroll reach steps in % (trusted SQL literal and the order of Heatmap.Scroll).
const heatmapDepths = "[10, 20, 30, 40, 50, 60, 70, 80, 90, 100]"

// heatmapScope validates q (defaults filled in) and returns the scope of the site's rows in the range.
func heatmapScope(orgID, siteID uint32, q *HeatmapQuery) (string, []any, error) {
	if q.Device == "" {
		q.Device = event.DeviceDesktop
	}
	if q.Type == "" {
		q.Type = event.HeatmapClick
	}
	if !slices.Contains([]string{event.DeviceDesktop, event.DeviceTablet, event.DeviceMobile}, q.Device) {
		return "", nil, invalid("device must be desktop, tablet or mobile")
	}
	if !slices.Contains([]string{event.HeatmapClick, event.HeatmapMove, event.HeatmapScroll}, q.Type) {
		return "", nil, invalid("type must be click, move or scroll")
	}
	if len(q.URL) > maxURLLen {
		return "", nil, invalid("url must be at most %d bytes", maxURLLen)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, heatmapMaxDays)
	if err != nil {
		return "", nil, err
	}
	return "org_id = ? AND site_id = ? AND hour >= ? AND hour < ?", []any{orgID, siteID, start, end}, nil
}

// maxURLLen bounds a heatmap page URL (the collector's URL limit).
const maxURLLen = 2048

// Heatmap computes the heatmap of q.URL (default: the page with the most page views) on site siteID of org orgID:
// four reads of one site's rows in the range (pages, totals and scroll reach, elements, points).
func (e *Engine) Heatmap(ctx context.Context, orgID, siteID uint32, q HeatmapQuery) (*Heatmap, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	scope, args, err := heatmapScope(orgID, siteID, &q)
	if err != nil {
		return nil, err
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	out := &Heatmap{URL: q.URL, Device: q.Device, Type: q.Type, Pages: []HeatmapPage{}, Elements: []HeatmapElement{},
		Scroll: []HeatmapReach{}, Points: []HeatmapPoint{}}
	query := func(sql string, extra []any, scan func(func(...any) error) error) error {
		rows, err := e.conn.Query(ctx, sql, append(slices.Clone(args), extra...)...)
		if err != nil {
			return fmt.Errorf("heatmap query: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			if err := scan(rows.Scan); err != nil {
				return fmt.Errorf("heatmap scan: %w", err)
			}
		}
		return rows.Err()
	}
	err = query("SELECT url, sumIf(n, kind = 'scroll' AND reach_from = 0) AS views, sumIf(n, kind = 'click') AS clicks FROM heatmaps WHERE "+
		scope+" GROUP BY url ORDER BY views DESC, clicks DESC, url LIMIT "+fmt.Sprint(heatmapPages), nil, func(scan func(...any) error) error {
		var p HeatmapPage
		if err := scan(&p.URL, &p.Views, &p.Clicks); err != nil {
			return err
		}
		out.Pages = append(out.Pages, p)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.URL == "" {
		if len(out.Pages) == 0 {
			return out, nil
		}
		out.URL = out.Pages[0].URL
	}
	page := scope + " AND url = ? AND device = ?"
	pageArgs := []any{out.URL, out.Device}
	var reach []uint64
	err = query("SELECT sumIf(n, kind = 'scroll' AND reach_from = 0), sumIf(n, kind = 'click'), "+
		"sumForEach(arrayMap(d -> if(kind = 'scroll' AND reach_from < d AND reach_to >= d, n, 0), "+heatmapDepths+")) FROM heatmaps WHERE "+page,
		pageArgs, func(scan func(...any) error) error { return scan(&out.Views, &out.Clicks, &reach) })
	if err != nil {
		return nil, err
	}
	share := func(n, of uint64) float64 {
		if of == 0 {
			return 0
		}
		return math.Round(float64(n)/float64(of)*1e4) / 1e4
	}
	for i, n := range reach {
		out.Scroll = append(out.Scroll, HeatmapReach{Depth: 10 * (i + 1), Views: n, Share: share(n, out.Views)})
	}
	err = query("SELECT selector, sum(n) AS c FROM heatmaps WHERE "+page+" AND kind = 'click' GROUP BY selector ORDER BY c DESC, selector LIMIT "+
		fmt.Sprint(heatmapElements), pageArgs, func(scan func(...any) error) error {
		var el HeatmapElement
		if err := scan(&el.Selector, &el.Clicks); err != nil {
			return err
		}
		el.Share = share(el.Clicks, out.Clicks)
		out.Elements = append(out.Elements, el)
		return nil
	})
	if err != nil || out.Type == event.HeatmapScroll {
		return out, err
	}
	// ponytail: the top 2000 points only; a page with more distinct click points (long, busy pages over long ranges)
	// loses its rarest ones in the overlay. Bin coarser in SQL if that shows.
	err = query("SELECT selector, x, y, px, py, sum(n) AS c FROM heatmaps WHERE "+page+" AND kind = ? "+
		"GROUP BY selector, x, y, px, py ORDER BY c DESC, selector, px, py LIMIT "+fmt.Sprint(heatmapMaxPoints),
		append(pageArgs, out.Type), func(scan func(...any) error) error {
			var (
				x, y uint8
				px   uint16
				py   uint32
				pt   HeatmapPoint
			)
			if err := scan(&pt.Selector, &x, &y, &px, &py, &pt.N); err != nil {
				return err
			}
			pt.X, pt.Y, pt.PX, pt.PY = int(x), int(y), int(px), int(py)
			out.Points = append(out.Points, pt)
			return nil
		})
	if err != nil {
		return nil, err
	}
	return out, nil
}
