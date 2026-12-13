package event

import "time"

// Heatmap device classes, by the viewport width of the page (HeatmapDevice).
const (
	DeviceDesktop = "desktop"
	DeviceTablet  = "tablet"
	DeviceMobile  = "mobile"
)

// HeatmapDevice classifies a viewport width in CSS px: mobile below 768, tablet below 1024, else desktop.
func HeatmapDevice(width int) string {
	switch {
	case width < 768:
		return DeviceMobile
	case width < 1024:
		return DeviceTablet
	}
	return DeviceDesktop
}

// Heatmap kinds (HeatmapRow.Kind).
const (
	HeatmapClick  = "click"
	HeatmapMove   = "move"
	HeatmapScroll = "scroll"
)

// Heatmap is what one page sent since its previous batch, checked by the collector: its clicks, mouse move cells and
// the step of its scroll reach. URL is the event's page URL without query and fragment.
type Heatmap struct {
	Device string         `json:"d"`
	Clicks []HeatmapPoint `json:"c,omitempty"`
	Moves  []HeatmapPoint `json:"m,omitempty"`
	// ReachFrom < ReachTo: the page's scroll reach (deepest viewport bottom, % of the document height) grew from
	// ReachFrom to ReachTo; the first batch of a page view starts at 0, so a page view adds up to one reach.
	ReachFrom uint8 `json:"rf,omitempty"`
	ReachTo   uint8 `json:"rt,omitempty"`
}

// HeatmapPoint is a click (Selector, X and Y in % of the element's box, PX and PY) or a move cell (PX, PY, N).
type HeatmapPoint struct {
	Selector string `json:"s,omitempty"`
	X        uint8  `json:"x,omitempty"`
	Y        uint8  `json:"y,omitempty"`
	PX       uint16 `json:"px"` // page x in ‰ of the document width
	PY       uint32 `json:"py"` // page y in CSS px from the top
	N        uint32 `json:"n,omitempty"`
}

// HeatmapRow is a row of the ClickHouse heatmaps table: counts per site, page, device class, kind and hour, with no
// visitor, visit or user id (ClickHouse 00023).
type HeatmapRow struct {
	OrgID, SiteID      uint32
	Hour               time.Time
	URL, Device, Kind  string
	Selector           string
	X, Y               uint8
	PX                 uint16
	PY                 uint32
	ReachFrom, ReachTo uint8
	N                  uint64
}

// HeatmapRows expands a heatmap event into its rows (none for other events).
func HeatmapRows(r Raw) []HeatmapRow {
	h := r.Heatmap
	if h == nil {
		return nil
	}
	base := HeatmapRow{OrgID: r.OrgID, SiteID: r.SiteID, Hour: r.Timestamp.UTC().Truncate(time.Hour), URL: r.URL, Device: h.Device}
	var out []HeatmapRow
	for _, c := range h.Clicks {
		row := base
		row.Kind, row.Selector, row.X, row.Y, row.PX, row.PY, row.N = HeatmapClick, c.Selector, c.X, c.Y, c.PX, c.PY, 1
		out = append(out, row)
	}
	for _, m := range h.Moves {
		row := base
		row.Kind, row.PX, row.PY, row.N = HeatmapMove, m.PX, m.PY, uint64(m.N)
		out = append(out, row)
	}
	if h.ReachTo > h.ReachFrom {
		row := base
		row.Kind, row.ReachFrom, row.ReachTo, row.N = HeatmapScroll, h.ReachFrom, h.ReachTo, 1
		out = append(out, row)
	}
	return out
}
