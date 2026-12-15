package collector

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// srcStore labels the events of store notifications in the collector metrics (internal/storenotify).
const srcStore = "store"

// errUnavailable is AcceptServer's retry error.
var errUnavailable = errors.New("events could not be queued, try again later")

// AcceptServer validates and publishes events of a trusted server integration of one site, the app store
// notifications (internal/storenotify), like events of an ingest token that covers only that site: no host check,
// ts without sent correction, the subscription rules, the site's consent mode and exclusions. The request r is the
// store's: its address and headers never describe the visitor, so the events count as a backend's without a
// forwarded visitor (one cookieless visitor per day). retry is true when the events could not be queued now (rate
// limit, salt, queue); another error lists the invalid events.
func (c *Collector) AcceptServer(r *http.Request, siteID uint32, ws []event.WireEvent) (retry bool, err error) {
	body, err := json.Marshal(ws)
	if err != nil {
		return false, err
	}
	tok := &sites.IngestToken{ID: -int64(siteID), Sites: []uint32{siteID}} // per-site rate bucket "t-<site>"
	ps, err := c.decodeValid(r.Context(), body, func(p *payload) { p.token, p.v1 = tok, true })
	if err != nil {
		eventsTotal.WithLabelValues(srcStore, "invalid").Add(float64(max(len(ps), 1)))
		return false, err
	}
	anon := r.Clone(r.Context())
	anon.RemoteAddr, anon.Header = "", http.Header{}
	if !c.publish(discard{}, anon, ps, srcStore) {
		return true, errUnavailable
	}
	return false, nil
}

// discard is a ResponseWriter for publish's answers that AcceptServer turns into its result.
type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(b []byte) (int, error) { return len(b), nil }
func (discard) WriteHeader(int)             {}
