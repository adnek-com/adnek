package collector

// Heatmaps (docs/tracking/heatmaps.md): a heatmap event carries one page's clicks, mouse move cells and scroll reach
// step (the tracker's adnek-hm.js). It is checked here, published without any visitor, user or address data, and
// written by ingest to the heatmaps table, never to events.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"

	"github.com/adnek-com/adnek/internal/event"
)

// Limits of one heatmap event.
const (
	maxHeatmapClicks   = 100
	maxHeatmapMoves    = 2000
	maxHeatmapSelector = 512
	maxHeatmapPageY    = 1_000_000 // px
	maxHeatmapMoveN    = 10_000
	maxViewport        = 20_000 // px
)

// hmPayload is the heatmap part of a heatmap event on the wire: the viewport width w, clicks c as
// [selector, x %, y %, page x ‰, page y px], move cells m as [page x ‰, page y px, count] and the scroll reach step
// s as [from %, to %].
type hmPayload struct {
	W float64       `json:"w"`
	C []hmClick     `json:"c"`
	M [][3]float64  `json:"m"`
	S []float64     `json:"s"`
	h event.Heatmap // validated (validateHeatmap)
}

// hmClick decodes a click array.
type hmClick struct {
	sel string
	n   [4]float64
}

func (c *hmClick) UnmarshalJSON(b []byte) error {
	var a []json.RawMessage
	if err := json.Unmarshal(b, &a); err != nil || len(a) != 5 || json.Unmarshal(a[0], &c.sel) != nil {
		return errors.New("a click is [selector, x, y, page x, page y]")
	}
	for i := range c.n {
		if err := json.Unmarshal(a[i+1], &c.n[i]); err != nil {
			return errors.New("a click is [selector, x, y, page x, page y]")
		}
	}
	return nil
}

// MarshalJSON keeps a click in the request key of a batch (requestKey).
func (c hmClick) MarshalJSON() ([]byte, error) {
	return json.Marshal([]any{c.sel, c.n[0], c.n[1], c.n[2], c.n[3]})
}

// whole reports whether f is an integer in [lo, hi].
func whole(f, lo, hi float64) bool { return f >= lo && f <= hi && f == math.Trunc(f) }

// validateHeatmap checks the heatmap part of a heatmap event and keeps it in p.hm.h; other events drop it.
func validateHeatmap(p *payload) error {
	if p.Type != event.TypeHeatmap {
		p.HM = nil
		return nil
	}
	hm := p.HM
	if hm == nil || !whole(hm.W, 1, maxViewport) {
		return fmt.Errorf("type heatmap needs hm.w, the viewport width (1-%d)", maxViewport)
	}
	if len(hm.C) > maxHeatmapClicks || len(hm.M) > maxHeatmapMoves {
		return fmt.Errorf("at most %d clicks and %d move cells per heatmap event", maxHeatmapClicks, maxHeatmapMoves)
	}
	h := event.Heatmap{Device: event.HeatmapDevice(int(hm.W))}
	for _, c := range hm.C {
		if c.sel == "" || len(c.sel) > maxHeatmapSelector || !whole(c.n[0], 0, 100) || !whole(c.n[1], 0, 100) ||
			!whole(c.n[2], 0, 1000) || !whole(c.n[3], 0, maxHeatmapPageY) {
			return fmt.Errorf("bad click: selector 1-%d bytes, x and y 0-100, page x 0-1000, page y 0-%d", maxHeatmapSelector, maxHeatmapPageY)
		}
		h.Clicks = append(h.Clicks, event.HeatmapPoint{Selector: c.sel, X: uint8(c.n[0]), Y: uint8(c.n[1]), PX: uint16(c.n[2]), PY: uint32(c.n[3])})
	}
	for _, m := range hm.M {
		if !whole(m[0], 0, 1000) || !whole(m[1], 0, maxHeatmapPageY) || !whole(m[2], 1, maxHeatmapMoveN) {
			return fmt.Errorf("bad move cell: page x 0-1000, page y 0-%d, count 1-%d", maxHeatmapPageY, maxHeatmapMoveN)
		}
		h.Moves = append(h.Moves, event.HeatmapPoint{PX: uint16(m[0]), PY: uint32(m[1]), N: uint32(m[2])})
	}
	if hm.S != nil {
		if len(hm.S) != 2 || !whole(hm.S[0], 0, 99) || !whole(hm.S[1], hm.S[0]+1, 100) {
			return errors.New("bad scroll reach: [from, to] with 0 <= from < to <= 100")
		}
		h.ReachFrom, h.ReachTo = uint8(hm.S[0]), uint8(hm.S[1])
	}
	hm.h = h
	return nil
}

// heatmapRaw strips a heatmap event down to what the heatmaps table keeps: site, time, the page URL without query
// and fragment, and the validated heatmap. No visitor, user, address, user agent or referrer leaves the collector.
func heatmapRaw(r event.Raw, p payload) event.Raw {
	u, _ := url.Parse(r.URL) // validated
	page := ""
	if u != nil {
		page = (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
	}
	h := p.HM.h
	return event.Raw{EventID: r.EventID, OrgID: r.OrgID, SiteID: r.SiteID, Timestamp: r.Timestamp, Type: event.TypeHeatmap,
		URL: page, Heatmap: &h}
}
