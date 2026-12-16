// Package ingest turns queued raw events into enriched, sessionised rows and writes them in batches.
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
)

// Writer persists enriched events (ClickHouse in production).
type Writer interface {
	WriteEvents(ctx context.Context, events []event.Event) error
}

// Enricher derives analytics fields from a raw event.
type Enricher interface {
	Enrich(r event.Raw) event.Event
}

var (
	eventsTotal = promauto.NewCounter(prometheus.CounterOpts{
		Name: "adnek_ingest_events_total",
		Help: "Events written by the ingest worker.",
	})
	batchDuration = promauto.NewHistogram(prometheus.HistogramOpts{
		Name:    "adnek_ingest_batch_duration_seconds",
		Help:    "Time to enrich, sessionise and write one batch, including the wait for the previous batch's write (successful batches only).",
		Buckets: prometheus.ExponentialBuckets(0.005, 2, 12),
	})
)

// Worker processes batches from the queue.
type Worker struct {
	w   Writer
	s   session.Store
	e   Enricher
	log *slog.Logger

	sites  SiteLookup // nil: org ids are not verified (see VerifyOrgs)
	orders OrderStore // nil: orders are not deduplicated (see DedupOrders)
	known  EventStore // nil: redeliveries are not checked (see DedupRedeliveries)
	fx     Rates      // nil: amounts in another currency are stored as 0 (see ConvertCurrencies)

	refundStore RefundStore     // nil: refunds are dropped (see BookRefunds)
	heatmaps    HeatmapWriter   // nil: heatmap events are dropped (see StoreHeatmaps)
	bots        BotWriter       // nil: bot hits are dropped (see StoreBots)
	recordings  RecordingWriter // nil: session recordings are dropped (see StoreRecordings)

	mu      sync.Mutex        // guards pending
	pending map[orderKey]bool // orders of batches being written (newOrders)
}

// NewWorker returns a Worker.
func NewWorker(w Writer, s session.Store, e Enricher, log *slog.Logger) *Worker {
	return &Worker{w: w, s: s, e: e, log: log}
}

// writeAttempts and writeRetryDelay bound the in-place INSERT retries of one batch (delay doubles per retry).
var (
	writeAttempts   = 3
	writeRetryDelay = time.Second
)

// write retries the INSERT of the same batch in place before failing it: the same events carry the same
// deduplication token, so an INSERT that committed although the client saw an error is dropped by ClickHouse,
// while a queue redelivery would regroup the events into another batch and duplicate them.
func (w *Worker) write(ctx context.Context, events []event.Event) error {
	delay := writeRetryDelay
	for attempt := 1; ; attempt++ {
		err := w.w.WriteEvents(ctx, events)
		if err == nil || attempt == writeAttempts {
			return err
		}
		w.log.Warn("write failed, retrying batch", "attempt", attempt, "events", len(events), "err", err)
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay *= 2
	}
}

// joinGrace is how long an event that never opens a visit (joinsOnly) may precede the pageview of its visit in the
// same batch and still join it (a page that throws while loading reports the error before its pageview is sent).
const joinGrace = 2 * time.Second

// joinsOnly reports whether r never opens a visit: it joins the visitor's live visit, without one it is stored
// visitless (session id 0) or, a page_engagement, dropped (see Handle). These are the passive types of
// event.PassiveTypesSQL that describe a page (engagement, product views, content impressions, forms, media) and
// exceptions (design errors §5.3; Handle lets an app's open a visit, see appException). App installs and updates open
// a visit like apps' other events; refunds are booked into their order's visit and never sessionised (refunds.go).
func joinsOnly(r event.Raw) bool {
	switch r.Type {
	case event.TypeEngagement, event.TypeProductView, event.TypeContentImpression, event.TypeForm, event.TypeMedia, event.TypeException:
		return true
	}
	return false
}

// sortTime orders a batch: by time, an event that never opens a visit (joinsOnly) as if joinGrace later, so on a tie
// or just before a pageview the pageview goes first and the event finds its visit (Live looks a timeout to both
// sides). They do not go last: an offline batch of two visits hours apart must join a crash to the first.
func sortTime(r event.Raw) time.Time {
	if joinsOnly(r) {
		return r.Timestamp.Add(joinGrace)
	}
	return r.Timestamp
}

// Handle matches queue.Handler: it sorts the batch by time (in place, see sortTime), enriches each event,
// assigns its session (an event that never opens a visit, joinsOnly, only joins a live one and otherwise stays
// visitless, session id 0, or is dropped; an app exception joins or opens one, see appException), stamps the
// session's visit-level fields (attribution, entry page, geo, device) on it, and returns the commit that writes the
// batch once (queue.Consume runs it while the next batch is handled; sessions are still assigned batch by batch in
// delivery order).
// A failed INSERT is retried in place (see write); any other error fails the whole batch so the queue
// redelivers it.
func (w *Worker) Handle(ctx context.Context, batch []event.Raw) (func(context.Context) error, error) {
	start := time.Now()
	batch = w.verified(ctx, batch)
	batch, heat := splitHeatmaps(batch) // heatmaps.go: never sessionised, never an events row
	batch, botRows := splitBots(batch)  // bots.go: bot hits go to bot_hits only
	batch, err := w.unwritten(ctx, batch)
	if err != nil {
		return nil, err
	}
	batch, orders, err := w.newOrders(ctx, batch)
	if err != nil {
		return nil, err
	}
	written := false // the commit releases the pending orders; a failure before it releases them here
	defer func() {
		if !written {
			w.release(orders)
		}
	}()
	batch, refunds, err := w.refunds(ctx, batch) // refunds.go: booked against their stored orders, not sessionised
	if err != nil {
		return nil, err
	}
	w.convert(batch) // currency.go
	slices.SortStableFunc(batch, func(a, b event.Raw) int { return sortTime(a).Compare(sortTime(b)) })
	events := make([]event.Event, 0, len(batch))
	var recs []event.RecordingChunk
	for _, r := range batch {
		if r.Recording != nil { // recording.go: joins its visit, never an event row
			rec, err := w.recording(ctx, r)
			if err != nil {
				return nil, err
			}
			recs = append(recs, rec)
			continue
		}
		if err := w.adopt(ctx, r); err != nil { // alias.go: before Enrich, which must not see the alias prop
			return nil, err
		}
		ev := w.e.Enrich(r)
		w.limitLocation(ctx, &ev)
		ref, rh := ev.Referrer, ev.ReferrerHost
		if ev.Channel == "direct" { // internal referrer of a visit restarted mid-browsing: not a source
			ref, rh = "", ""
		}
		var s session.Session
		if joinsOnly(r) && (r.Type != event.TypeException || !w.appException(ctx, r)) {
			live, ok, err := w.s.Live(ctx, r.SiteID, r.VisitorID, r.Timestamp)
			if err != nil {
				return nil, fmt.Errorf("look up session: %w", err)
			}
			switch {
			case !ok && r.Type == event.TypeEngagement:
				// The time report of a page whose visit has ended (a tab left open past the timeout) belongs to that
				// visit's last pageview, not to a visit of its own. Dropped: stored visitless it would count the
				// pageview a second time in time on page and scroll depth (engagedKey is per visit), and a heartbeat
				// (also Matomo's ping=1) only extends a visit.
				continue
			case !ok: // a view or interaction that really happened: kept visitless for its own reports
				events = append(events, ev)
				continue
			case r.Type == event.TypeException:
				s = live // joins without extending the visit
			default:
				// Engagement (the heartbeat), views and interactions extend the live visit as before; without
				// attribution, so a campaign in the page's URL cannot start a new visit.
				// ponytail: two store calls; a visit that expires between them (Valkey key TTL, memory eviction)
				// is reopened without attribution. A Store method that only extends a live visit is the upgrade.
				if s, err = w.s.Session(ctx, r.SiteID, r.VisitorID, r.Timestamp, session.Attribution{}); err != nil {
					return nil, fmt.Errorf("assign session: %w", err)
				}
			}
		} else {
			var err error
			s, err = w.s.Session(ctx, r.SiteID, r.VisitorID, r.Timestamp, session.Attribution{
				Channel: ev.Channel, Referrer: ref, ReferrerHost: rh,
				UTMSource: ev.UTMSource, UTMMedium: ev.UTMMedium, UTMCampaign: ev.UTMCampaign,
				UTMTerm: ev.UTMTerm, UTMContent: ev.UTMContent, EntryPath: ev.Path,
				Country: ev.Country, Region: ev.Region, City: ev.City,
				DeviceType: ev.DeviceType, OS: ev.OS, OSVersion: ev.OSVersion, Browser: ev.Browser, BrowserVersion: ev.BrowserVersion,
				Screen: ev.Screen, Language: ev.Language, DeviceModel: ev.DeviceModel,
				AppVersion: ev.AppVersion, AppBuild: ev.AppBuild, Platform: ev.Platform,
			})
			if err != nil {
				return nil, fmt.Errorf("assign session: %w", err)
			}
		}
		a := s.Attribution
		ev.SessionID = s.ID
		ev.Channel, ev.Referrer, ev.ReferrerHost = a.Channel, a.Referrer, a.ReferrerHost
		ev.UTMSource, ev.UTMMedium, ev.UTMCampaign, ev.UTMTerm, ev.UTMContent = a.UTMSource, a.UTMMedium, a.UTMCampaign, a.UTMTerm, a.UTMContent
		ev.EntryPath = a.EntryPath
		ev.Country, ev.Region, ev.City = a.Country, a.Region, a.City
		ev.DeviceType, ev.OS, ev.OSVersion, ev.Browser, ev.BrowserVersion = a.DeviceType, a.OS, a.OSVersion, a.Browser, a.BrowserVersion
		ev.Screen, ev.Language, ev.DeviceModel = a.Screen, a.Language, a.DeviceModel
		ev.AppVersion, ev.AppBuild, ev.Platform = a.AppVersion, a.AppBuild, a.Platform
		events = append(events, ev)
	}
	events = append(events, refunds...)
	written = true
	return func(ctx context.Context) error {
		defer w.release(orders)
		if err := w.writeBots(ctx, botRows); err != nil {
			return err
		}
		if err := w.writeRecordings(ctx, recs); err != nil { // before the events: chunks are idempotent, events are not
			return err
		}
		if err := w.write(ctx, events); err != nil {
			return fmt.Errorf("write %d events: %w", len(events), err)
		}
		if err := w.writeHeatmaps(ctx, heat); err != nil { // after the events: a redelivery skips those as written
			return err
		}
		eventsTotal.Add(float64(len(events)))
		batchDuration.Observe(time.Since(start).Seconds())
		w.log.Debug("batch written", "events", len(events), "took", time.Since(start))
		return nil
	}, nil
}

// appException reports whether an exception comes from an app (props.source app, an app:// screen or an app site):
// it keeps the visit behaviour of apps and joins or opens a visit, still passive. An app SDK sends a native crash
// with the next launch, often as the only event of the crashed launch, and crash-free visits need it in a visit.
func (w *Worker) appException(ctx context.Context, r event.Raw) bool {
	if r.Props[event.PropSource] == "app" || strings.HasPrefix(r.URL, "app://") {
		return true
	}
	if w.sites != nil {
		if s, ok := w.sites.Lookup(ctx, r.SiteID); ok {
			return s.Kind == sites.KindApp
		}
	}
	return false
}
