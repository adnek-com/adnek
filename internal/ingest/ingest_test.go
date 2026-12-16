package ingest

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeWriter struct {
	calls   int
	events  []event.Event
	err     error
	okAfter int // > 0: err only for the first okAfter calls
}

func (f *fakeWriter) WriteEvents(_ context.Context, evs []event.Event) error {
	f.calls++
	if f.err != nil && (f.okAfter == 0 || f.calls <= f.okAfter) {
		return f.err
	}
	f.events = append(f.events, evs...)
	return nil
}

// handle runs both steps of Worker.Handle, as queue.Consume does.
func handle(w *Worker, batch []event.Raw) error {
	commit, err := w.Handle(context.Background(), batch)
	if err != nil {
		return err
	}
	return commit(context.Background())
}

type fakeEnricher struct{}

// Enrich derives per-event attribution like the real enricher: UTMs from the URL, channel from them
// or the referrer (internal referrers are direct); language passes through.
func (fakeEnricher) Enrich(r event.Raw) event.Event {
	u, _ := url.Parse(r.URL)
	ref, _ := url.Parse(r.Referrer)
	q := u.Query()
	ev := event.Event{EventID: r.EventID, SiteID: r.SiteID, VisitorID: r.VisitorID, Timestamp: r.Timestamp,
		URL: r.URL, Path: u.Path, Referrer: r.Referrer, ReferrerHost: ref.Host, Language: r.Language, Type: r.Type, Ecommerce: r.Ecommerce,
		UTMSource: q.Get("utm_source"), UTMMedium: q.Get("utm_medium"), UTMCampaign: q.Get("utm_campaign"),
		UTMTerm: q.Get("utm_term"), UTMContent: q.Get("utm_content"), Channel: "direct"}
	switch {
	case ev.UTMSource != "" || ev.UTMCampaign != "":
		ev.Channel = "campaign"
	case ev.ReferrerHost == u.Host:
		ev.Channel = "direct"
	case ev.ReferrerHost != "":
		ev.Channel = "search"
	}
	return ev
}

type failingStore struct{}

func (failingStore) Session(context.Context, uint32, uint64, time.Time, session.Attribution) (session.Session, error) {
	return session.Session{}, errors.New("valkey down")
}

func (failingStore) Adopt(context.Context, uint32, uint64, uint64, time.Time) error {
	return errors.New("valkey down")
}

func (failingStore) Live(context.Context, uint32, uint64, time.Time) (session.Session, bool, error) {
	return session.Session{}, false, errors.New("valkey down")
}

func raw(site uint32, vid uint64, at time.Time, url string) event.Raw {
	return event.Raw{EventID: uuid.New(), SiteID: site, VisitorID: vid, Timestamp: at, URL: url}
}

func TestHandle(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	batch := []event.Raw{
		raw(1, 7, t0.Add(2*time.Minute), "/b"),
		raw(1, 7, t0, "/a"),
		raw(1, 8, t0.Add(time.Minute), "/x"),
		raw(1, 7, t0.Add(3*time.Hour), "/c"), // after timeout: new session
	}

	w := &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log), batch); err != nil {
		t.Fatal(err)
	}
	if w.calls != 1 || len(w.events) != 4 {
		t.Fatalf("calls=%d events=%d, want one write of 4", w.calls, len(w.events))
	}
	var urls []string
	for _, e := range w.events {
		urls = append(urls, e.URL)
		if e.SessionID == 0 {
			t.Errorf("event %s has no session", e.URL)
		}
	}
	if got := urls[0] + urls[1] + urls[2] + urls[3]; got != "/a/x/b/c" {
		t.Errorf("order = %v, want sorted by time", urls)
	}
	a, x, b, c := w.events[0], w.events[1], w.events[2], w.events[3]
	if a.SessionID != b.SessionID || a.SessionID == x.SessionID || a.SessionID == c.SessionID {
		t.Errorf("sessions a=%d b=%d x=%d c=%d", a.SessionID, b.SessionID, x.SessionID, c.SessionID)
	}
}

// TestHandleAttribution checks that every event of a visit carries the visit's attribution and device
// fields (from its first event), also when the visit spans several batches, that a new campaign starts a
// new visit, and that a visit restarted with an internal referrer is direct without a referrer.
func TestHandleAttribution(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	ev := func(minute int, u, ref string) event.Raw {
		r := raw(1, 7, t0.Add(time.Duration(minute)*time.Minute), u)
		r.Referrer, r.Language = ref, "lang-"+strconv.Itoa(minute)
		return r
	}
	batches := [][]event.Raw{
		{ // out of order: the google landing is the visit's first event
			ev(1, "https://example.com/pricing", "https://example.com/blog"),
			ev(0, "https://example.com/blog?x=1", "https://google.com/search"),
		},
		{
			ev(5, "https://example.com/signup", "https://example.com/pricing"),
			ev(6, "https://example.com/promo?utm_source=nl&utm_medium=email&utm_campaign=spring", ""),
		},
		{
			ev(7, "https://example.com/buy", "https://example.com/promo"),
			ev(8, "https://example.com/promo?utm_source=nl&utm_campaign=spring&utm_content=b", "https://example.com/buy"),
		},
		{ // 52 minutes idle: the tab is used again, with the last page as referrer
			ev(60, "https://example.com/pricing", "https://example.com/buy"),
		},
	}
	w := &fakeWriter{}
	wk := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log)
	for _, b := range batches {
		if err := handle(wk, b); err != nil {
			t.Fatal(err)
		}
	}

	google := event.Event{Channel: "search", Referrer: "https://google.com/search", ReferrerHost: "google.com", EntryPath: "/blog", Language: "lang-0"}
	spring := event.Event{Channel: "campaign", UTMSource: "nl", UTMMedium: "email", UTMCampaign: "spring", EntryPath: "/promo", Language: "lang-6"}
	restarted := event.Event{Channel: "direct", EntryPath: "/pricing", Language: "lang-60"}
	want := []struct {
		path  string
		visit int
		attr  event.Event
	}{
		{"/blog", 1, google},
		{"/pricing", 1, google},
		{"/signup", 1, google}, // later batch
		{"/promo", 2, spring},  // new campaign
		{"/buy", 2, spring},    // later batch
		{"/promo", 2, spring},  // same campaign again: same visit, first event's medium/content kept
		{"/pricing", 3, restarted},
	}
	if len(w.events) != len(want) {
		t.Fatalf("events=%d, want %d", len(w.events), len(want))
	}
	visits := map[int]uint64{}
	for i, wt := range want {
		e := w.events[i]
		got := event.Event{Channel: e.Channel, Referrer: e.Referrer, ReferrerHost: e.ReferrerHost,
			UTMSource: e.UTMSource, UTMMedium: e.UTMMedium, UTMCampaign: e.UTMCampaign,
			UTMTerm: e.UTMTerm, UTMContent: e.UTMContent, EntryPath: e.EntryPath, Language: e.Language}
		if e.Path != wt.path || !reflect.DeepEqual(got, wt.attr) {
			t.Errorf("event %d %s: attribution %+v, want %s %+v", i, e.Path, got, wt.path, wt.attr)
		}
		if id, ok := visits[wt.visit]; ok && id != e.SessionID {
			t.Errorf("event %d: session %d, want visit %d's session %d", i, e.SessionID, wt.visit, id)
		}
		visits[wt.visit] = e.SessionID
	}
	if visits[1] == visits[2] || visits[2] == visits[3] {
		t.Error("campaign change and timeout must start new sessions")
	}
}

func TestHandleErrors(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	batch := []event.Raw{raw(1, 1, time.Now(), "/")}

	defer func(d time.Duration) { writeRetryDelay = d }(writeRetryDelay)
	writeRetryDelay = time.Millisecond
	w := &fakeWriter{err: errors.New("clickhouse down")}
	if err := handle(NewWorker(w, session.NewMemory(time.Minute, 0), fakeEnricher{}, log), batch); err == nil || w.calls != writeAttempts {
		t.Errorf("writer error must fail the batch after %d attempts (err=%v, writes=%d)", writeAttempts, err, w.calls)
	}
	w = &fakeWriter{err: errors.New("timeout"), okAfter: 1}
	if err := handle(NewWorker(w, session.NewMemory(time.Minute, 0), fakeEnricher{}, log), batch); err != nil || w.calls != 2 || len(w.events) != 1 {
		t.Errorf("a transient write error must be retried with the same batch (err=%v, writes=%d, events=%d)", err, w.calls, len(w.events))
	}
	w = &fakeWriter{}
	if err := handle(NewWorker(w, failingStore{}, fakeEnricher{}, log), batch); err == nil || w.calls != 0 {
		t.Errorf("session error must fail the batch before writing (err=%v, writes=%d)", err, w.calls)
	}
}

// TestHandleExceptionsNeverOpenVisits: an exception joins the visitor's live visit (also one whose pageview follows
// within seconds in the same batch) without extending it; without a live visit it is stored visitless (session id 0), and the next pageview
// still starts a fresh visit.
func TestHandleExceptionsNeverOpenVisits(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	exc := func(vid uint64, at time.Time) event.Raw {
		r := raw(1, vid, at, "/x")
		r.Type = event.TypeException
		return r
	}
	pv := func(vid uint64, at time.Time, u string) event.Raw {
		r := raw(1, vid, at, u)
		r.Type = event.TypePageview
		return r
	}
	w := &fakeWriter{}
	worker := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log)
	if err := handle(worker, []event.Raw{
		exc(7, t0), // before the pageview of the same batch: joins its visit
		pv(7, t0.Add(time.Second), "/?utm_source=x"),
		exc(8, t0),                     // visitor 8 has no visit: visitless
		exc(7, t0.Add(29*time.Minute)), // within the timeout of the pageview
	}); err != nil {
		t.Fatal(err)
	}
	if err := handle(worker, []event.Raw{
		exc(7, t0.Add(40*time.Minute)), // the visit timed out: visitless
	}); err != nil {
		t.Fatal(err)
	}
	if err := handle(worker, []event.Raw{
		pv(7, t0.Add(75*time.Minute), "/next"), // 35 min after the last exception: a new visit (exceptions did not extend it)
	}); err != nil {
		t.Fatal(err)
	}
	by := map[string][]event.Event{}
	for _, e := range w.events {
		k := strconv.FormatUint(e.VisitorID, 10) + e.Type
		by[k] = append(by[k], e)
	}
	visit := by["7pageview"][0]
	for i, e := range by["7exception"][:2] {
		if e.SessionID != visit.SessionID || e.Channel != "campaign" {
			t.Errorf("exception %d: session %d channel %q, want the visit %d and its attribution", i, e.SessionID, e.Channel, visit.SessionID)
		}
	}
	if e := by["7exception"][2]; e.SessionID != 0 {
		t.Errorf("exception after the timeout joined session %d", e.SessionID)
	}
	if by["8exception"][0].SessionID != 0 {
		t.Error("an exception opened a visit")
	}
	if next := by["7pageview"][1]; next.SessionID == 0 || next.SessionID == visit.SessionID {
		t.Errorf("pageview after the gap: session %d (visit %d)", next.SessionID, visit.SessionID)
	}
}

// TestHandleExceptionOfflineBatch: a batch holds two visits hours apart (an app or page that was offline); the crash of
// the first joins the first, not the second, and an exception on the pageview's timestamp still joins its visit.
func TestHandleExceptionOfflineBatch(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	typed := func(typ string, vid uint64, at time.Time, u string) event.Raw {
		r := raw(1, vid, at, u)
		r.Type = typ
		return r
	}
	w := &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log), []event.Raw{
		typed(event.TypePageview, 7, t0.Add(2*time.Hour), "/second"),
		typed(event.TypeException, 7, t0.Add(5*time.Minute), "/first"),
		typed(event.TypePageview, 7, t0, "/first"),
		typed(event.TypePageview, 7, t0.Add(10*time.Minute), "/first/more"),
		typed(event.TypeException, 8, t0, "/x"), // same timestamp as its pageview, listed first
		typed(event.TypePageview, 8, t0, "/x"),
	}); err != nil {
		t.Fatal(err)
	}
	session := map[string]uint64{}
	for _, e := range w.events {
		session[strconv.FormatUint(e.VisitorID, 10)+e.Type+e.URL] = e.SessionID
	}
	first, second := session["7pageview/first"], session["7pageview/second"]
	if first == 0 || second == 0 || first == second || session["7pageview/first/more"] != first {
		t.Fatalf("visits: %v", session)
	}
	if got := session["7exception/first"]; got != first {
		t.Errorf("crash of the first visit: session %d, want %d (second visit %d)", got, first, second)
	}
	if got := session["8exception/x"]; got == 0 || got != session["8pageview/x"] {
		t.Errorf("exception on its pageview's timestamp: session %d, want %d", got, session["8pageview/x"])
	}
}

// TestHandleAppExceptionsOpenVisits: an app exception (props.source app, an app:// screen or an app site) keeps the
// visit behaviour of apps: a crash sent with the next launch, alone in its batch, opens the crashed launch's visit;
// a website's exception without a visit stays visitless.
func TestHandleAppExceptionsOpenVisits(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	exc := func(site uint32, vid uint64, u string, props map[string]string) event.Raw {
		r := raw(site, vid, t0, u)
		r.Type, r.Props = event.TypeException, props
		return r
	}
	w := &fakeWriter{}
	worker := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log).
		VerifyOrgs(siteMap{1: {ID: 1, Kind: sites.KindApp}, 2: {ID: 2, Kind: sites.KindWebsite}})
	for _, r := range []event.Raw{
		exc(1, 1, "https://ignored.example/", nil),                                 // app site
		exc(2, 2, "app://com.example.shop/cart", nil),                              // app screen
		exc(2, 3, "https://shop.example/", map[string]string{"source": "app"}),     // app source
		exc(2, 4, "https://shop.example/", map[string]string{"source": "browser"}), // website: visitless
	} {
		r.OrgID = 0
		if err := handle(worker, []event.Raw{r}); err != nil {
			t.Fatal(err)
		}
	}
	for _, e := range w.events {
		if app := e.VisitorID != 4; app != (e.SessionID != 0) {
			t.Errorf("visitor %d: session %d (app exception: %v)", e.VisitorID, e.SessionID, app)
		}
	}
	if len(w.events) != 4 {
		t.Errorf("%d events", len(w.events))
	}
}

// TestHandlePassiveNeverOpensVisits: page_engagement, product_view, content_impression, form and media join the live
// visit (also one whose pageview follows within seconds in the same batch) and extend it like before; without a live
// visit they open none: views and interactions are stored visitless (session id 0), an engagement report is dropped.
// App installs still open a visit.
func TestHandlePassiveNeverOpensVisits(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	typed := func(typ string, vid uint64, at time.Time) event.Raw {
		u := "/p?utm_source=other" // a campaign in the URL of a passive event never starts a visit
		if typ == event.TypePageview || typ == event.TypeAppInstall {
			u = "/p"
		}
		r := raw(1, vid, at, u)
		r.Type = typ
		return r
	}
	for _, typ := range []string{event.TypeEngagement, event.TypeProductView, event.TypeContentImpression, event.TypeForm, event.TypeMedia} {
		t.Run(typ, func(t *testing.T) {
			w := &fakeWriter{}
			worker := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log)
			if err := handle(worker, []event.Raw{
				typed(typ, 7, t0), // before its pageview in the same batch: joins it
				typed(event.TypePageview, 7, t0.Add(time.Second)),
				typed(typ, 7, t0.Add(25*time.Minute)), // live visit: joins and extends it
				typed(typ, 8, t0),                     // no visit
			}); err != nil {
				t.Fatal(err)
			}
			if err := handle(worker, []event.Raw{
				typed(event.TypePageview, 7, t0.Add(50*time.Minute)), // within the timeout of the passive event
				typed(typ, 7, t0.Add(3*time.Hour)),                   // the visit ended
			}); err != nil {
				t.Fatal(err)
			}
			by := map[string][]event.Event{}
			for _, e := range w.events {
				by[strconv.FormatUint(e.VisitorID, 10)+e.Type] = append(by[strconv.FormatUint(e.VisitorID, 10)+e.Type], e)
			}
			visit := by["7pageview"][0].SessionID
			if visit == 0 || by["7pageview"][1].SessionID != visit {
				t.Fatalf("pageviews: %+v (a passive event must extend the visit)", by["7pageview"])
			}
			passive := by["7"+typ]
			for i, e := range passive[:2] {
				if e.SessionID != visit || e.Channel != "direct" {
					t.Errorf("%d: session %d channel %q, want the visit %d and its attribution", i, e.SessionID, e.Channel, visit)
				}
			}
			late := append(by["8"+typ], passive[2:]...)
			if typ == event.TypeEngagement {
				if len(late) != 0 {
					t.Errorf("engagement without a visit stored: %+v", late)
				}
				return
			}
			if len(late) != 2 || late[0].SessionID != 0 || late[1].SessionID != 0 {
				t.Errorf("without a visit: %+v, want 2 visitless rows", late)
			}
		})
	}
	w := &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, log), []event.Raw{typed(event.TypeAppInstall, 9, t0)}); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 1 || w.events[0].SessionID == 0 {
		t.Errorf("app install: %+v, want a visit", w.events)
	}
}
