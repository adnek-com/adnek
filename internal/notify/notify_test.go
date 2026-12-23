package notify

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/egress"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/mail"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestPeriods(t *testing.T) {
	berlin, _ := time.LoadLocation("Europe/Berlin")
	// Thursday 10 Dec 2026, 14:20 in Berlin (13:20 UTC).
	now := time.Date(2026, 12, 10, 13, 20, 0, 0, time.UTC)
	for _, c := range []struct {
		kind       string
		start, end string
	}{
		{PeriodHour, "2026-12-10T13:00:00+01:00", "2026-12-10T14:00:00+01:00"},
		{PeriodDay, "2026-12-09T00:00:00+01:00", "2026-12-10T00:00:00+01:00"},
		{PeriodWeek, "2026-11-30T00:00:00+01:00", "2026-12-07T00:00:00+01:00"},
		{"month", "2026-11-01T00:00:00+01:00", "2026-12-01T00:00:00+01:00"},
	} {
		w := lastComplete(c.kind, now, berlin)
		if got := w.Start.In(berlin).Format(time.RFC3339) + " " + w.End.In(berlin).Format(time.RFC3339); got != c.start+" "+c.end {
			t.Errorf("%s: %s, want %s %s", c.kind, got, c.start, c.end)
		}
	}
	// DST: the day of the switch to summer time has 23 hours; weeks still start on Monday 00:00 local.
	d := periodAt(PeriodDay, time.Date(2026, 3, 29, 12, 0, 0, 0, berlin), berlin)
	if h := d.End.Sub(d.Start); h != 23*time.Hour {
		t.Errorf("DST day = %v", h)
	}
	if k := key(PeriodHour, Window{Start: time.Date(2026, 12, 10, 13, 0, 0, 0, time.UTC)}, berlin); k != "2026-12-10T14:00:00+01:00" {
		t.Errorf("hour key %s", k)
	}
	if f, to := days(d.Start, d.End, berlin); f != "2026-03-29" || to != "2026-03-29" {
		t.Errorf("days %s %s", f, to)
	}
}

func TestHoldsAndSimulate(t *testing.T) {
	p := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		cond       string
		thr, cur   float64
		prev       *float64
		pp, holdsV bool
	}{
		{Above, 100, 101, nil, false, true},
		{Above, 100, 100, nil, false, false},
		{Below, 100, 99, nil, false, true},
		{ChangePctUp, 20, 120, p(100), false, true},
		{ChangePctUp, 20, 119, p(100), false, false},
		{ChangePctDown, 50, 40, p(100), false, true},
		{ChangePctDown, 50, 40, p(0), false, false}, // previous 0 never fires
		{ChangePctUp, 20, 120, nil, false, false},
		{ChangePctUp, 5, 47.5, p(42), true, true}, // bounce rate +5.5 pp
		{ChangePctUp, 5, 46.5, p(42), true, false},
	} {
		if got := holds(c.cond, c.thr, c.cur, c.prev, c.pp); got != c.holdsV {
			t.Errorf("holds(%s %v, %v vs %v pp=%v) = %v", c.cond, c.thr, c.cur, c.prev, c.pp, got)
		}
	}
	// Fires once when crossing, again only after resolving.
	h := []bool{false, true, true, false, true, true}
	if fired, want := fires(h), []bool{false, true, false, false, true, false}; !equal(fired, want) {
		t.Errorf("fired %v, want %v (holds %v)", fired, want, h)
	}
}

func equal(a, b []bool) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestFormat(t *testing.T) {
	for _, c := range []struct {
		v          float64
		unit, want string
	}{
		{1234567, semantic.UnitCount, "1,234,567"}, {12.5, semantic.UnitPercent, "12.5 %"}, {83, semantic.UnitSeconds, "1 min 23 s"},
		{3.456, semantic.UnitRatio, "3.46"}, {1234.5, "currency", "1,234.50 EUR"}, {-1500, semantic.UnitCount, "-1,500"},
	} {
		if got := formatValue(i18n.EN, c.v, c.unit, "EUR"); got != c.want {
			t.Errorf("formatValue(%v, %s) = %q, want %q", c.v, c.unit, got, c.want)
		}
	}
	for _, c := range []struct {
		cur, prev        float64
		unit, good, text string
		tone             string
	}{
		{112, 100, semantic.UnitCount, semantic.GoodUp, "▲ 12 %", "good"},
		{95, 100, semantic.UnitCount, semantic.GoodUp, "▼ 5.0 %", "bad"},
		{45, 40, semantic.UnitPercent, semantic.GoodDown, "▲ 5.0 pp", "bad"},
		{5, 0, semantic.UnitCount, semantic.GoodUp, "New", "neutral"},
		{100.2, 100, semantic.UnitCount, semantic.GoodUp, "0 %", "neutral"},
	} {
		text, tone := change(i18n.EN, c.cur, c.prev, c.unit, c.good)
		if text != c.text || tone != c.tone {
			t.Errorf("change(%v, %v) = %q %s, want %q %s", c.cur, c.prev, text, tone, c.text, c.tone)
		}
	}
	l := labels{cat: semantic.DefaultCatalog(), goals: map[int64]string{7: "Signup"}, lang: i18n.EN}
	if got := ruleText(l, AlertRule{Metric: "visits", Period: PeriodDay, Condition: Below, Threshold: 100}, "EUR"); got != "Visits below 100 per day" {
		t.Errorf("rule %q", got)
	}
	if got := ruleText(l, AlertRule{Metric: "bounce_rate", Period: PeriodWeek, Condition: ChangePctUp, Threshold: 5}, "EUR"); got != "Bounce rate up 5 pp vs previous week" {
		t.Errorf("rule %q", got)
	}
	if got := ruleText(l, AlertRule{Metric: "goal:7:conversions", Period: PeriodHour, Condition: Above, Threshold: 3}, "EUR"); got != "Signup · conversions above 3 per hour" {
		t.Errorf("rule %q", got)
	}
	if got := fileName("Shop – Top pages!", ".csv"); got != "shop-top-pages.csv" {
		t.Errorf("fileName %q", got)
	}
}

func TestValidate(t *testing.T) {
	cat := semantic.DefaultCatalog()
	ok := AlertRule{Metric: "visits", Period: PeriodDay, Condition: Below, Threshold: 100, Filter: "country==DE"}
	if err := ValidateRule(cat, ok); err != nil {
		t.Fatal(err)
	}
	for name, r := range map[string]AlertRule{
		"metric":  {Metric: "nope", Period: PeriodDay, Condition: Above},
		"period":  {Metric: "visits", Period: "month", Condition: Above},
		"filter":  {Metric: "visits", Period: PeriodDay, Condition: Above, Filter: "nope==1"},
		"visitor": {Metric: "visits", Period: PeriodDay, Condition: Above, Filter: "visitor_id==1"},
		"change":  {Metric: "visits", Period: PeriodDay, Condition: ChangePctUp, Threshold: 0},
	} {
		if err := ValidateRule(cat, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := ValidateRule(cat, AlertRule{Metric: "goal:3:conversions", Period: PeriodDay, Condition: Above, Threshold: 1}); err != nil {
		t.Errorf("goal metric: %v", err)
	}
	r := ReportFields{Name: "Weekly", SiteIDs: []uint32{1}, Period: Weekly, SendHour: 8, Timezone: "Europe/Berlin",
		MemberIDs: []int64{1}, Sections: []Section{{Kind: "kpis", Metrics: []string{"visitors", "visits"}},
			{Kind: "top", Dimension: "page", Metrics: []string{"pageviews"}, Limit: 10}}}
	if err := ValidateReport(cat, r); err != nil {
		t.Fatal(err)
	}
	bad := r
	bad.Sections = []Section{{Kind: "top", Dimension: "visitor_id", Metrics: []string{"visits"}}}
	if err := ValidateReport(cat, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("visitor-level top list: %v", err)
	}
	bad.Sections, bad.Name = r.Sections, "Weekly\r\nBcc: x@evil.example"
	if err := ValidateReport(cat, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("line break in name: %v", err)
	}
	bad.Name = r.Name
	bad.Sections, bad.Timezone = r.Sections, "Local"
	if err := ValidateReport(cat, bad); !errors.Is(err, ErrInvalid) {
		t.Errorf("Local timezone: %v", err)
	}
	for u, want := range map[string]bool{
		"https://hooks.slack.com/services/T/B/x": true, "http://hooks.slack.com/x": false, "https://u:p@x.example/": false,
		"https://x.example/#f": false, "ftp://x.example": false, "https://": false,
	} {
		if _, err := ValidateChannelURL(u); (err == nil) != want {
			t.Errorf("ValidateChannelURL(%q) = %v", u, err)
		}
	}
}

func testNotice() notice {
	site := sites.Site{ID: 3, OrgID: 1, Name: `Shop <b>"x"</b>`, Domain: "shop.example", Currency: "EUR"}
	a := Alert{ID: 9, OrgID: 1, SiteID: 3, Name: "Low traffic", AlertRule: AlertRule{Metric: "visits", Period: PeriodDay, Condition: Below, Threshold: 100, Filter: "country==DE"}}
	s := &Service{Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example/"}
	w := Window{time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	prev := 412.0
	return s.alertNotice(context.Background(), a, site, EventFired, w, 87, verdict{prev: &prev}, time.UTC, i18n.EN)
}

func TestAlertMessages(t *testing.T) {
	n := testNotice()
	m, err := n.email()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Visits below 100 per day", "87", "412", "▼ 79 %", "Wed 9 Dec 2026",
		"https://adnek.example/sites/3?from=2026-12-09&amp;to=2026-12-09&amp;f=country%3D%3DDE", "&lt;b&gt;", "color:#c2272d"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("HTML lacks %q", want)
		}
	}
	for _, bad := range []string{"ZgotmplZ", "<img", "<script", `<b>"x"</b>`} {
		if strings.Contains(m.HTML, bad) {
			t.Errorf("HTML contains %q", bad)
		}
	}
	if !strings.HasPrefix(m.Subject, "Alert: Visits below 100 per day on Shop") || !strings.Contains(m.Text, "Open the report: https://adnek.example/sites/3") {
		t.Errorf("subject %q text %q", m.Subject, m.Text)
	}
	var slack map[string]string
	if err := json.Unmarshal(n.slack(), &slack); err != nil || !strings.Contains(slack["text"], "&lt;b&gt;") {
		t.Errorf("slack %v %v", slack, err)
	}
	var teams struct {
		Attachments []struct {
			ContentType string `json:"contentType"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(n.teams(), &teams); err != nil || teams.Attachments[0].ContentType != "application/vnd.microsoft.card.adaptive" {
		t.Errorf("teams %+v %v", teams, err)
	}
	var p WebhookPayload
	if err := json.Unmarshal(n.webhook(time.Now()), &p); err != nil || p.Type != "alert.fired" || p.Value != 87 || p.Alert.ID != 9 || !strings.HasPrefix(p.ID, "evt_") {
		t.Errorf("webhook %+v %v", p, err)
	}
}

func TestReportEmail(t *testing.T) {
	s := &Service{BaseURL: "https://adnek.example"}
	v := reportView{Lang: i18n.EN, Name: "Weekly", Title: "Weekly report: 30 Nov – 6 Dec 2026", Compare: "the previous week",
		Sites: []siteView{{Name: "Shop", URL: "https://adnek.example/sites/1", Sections: []sectionView{
			{Title: "Key figures", Columns: []string{"Metric", "Value", "Change"}, Rows: [][]cell{{{Text: "Visits"}, {Text: "1,200"}, {Text: "▲ 12 %", Tone: "good"}}},
				csv: [][]string{{"metric", "value", "previous"}, {"visits", "1200", "1071"}}},
			{Title: "Top pages", Error: "could not be computed"},
		}}}}
	m, err := s.reportEmail("Acme", Report{ReportFields: ReportFields{Name: "Weekly", CSV: true}}, v)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<th scope="col"`, `<th scope="row"`, "color:#1d7d3e;", "<caption", "✕ Top pages: could not be computed", `lang="en"`} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("report HTML lacks %q", want)
		}
	}
	if len(m.Attachments) != 1 || m.Attachments[0].Name != "shop-key-figures.csv" || !strings.Contains(string(m.Attachments[0].Data), "visits,1200,1071") {
		t.Errorf("attachments %+v", m.Attachments)
	}
}

// fakeChannels serves one sealed channel (GetChannel) and records log rows; the rest of the store is unused.
type fakeChannels struct {
	Store
	ch   Channel
	rows []Delivery
}

func (f *fakeChannels) GetChannel(_ context.Context, orgID uint32, id int64) (Channel, error) {
	if orgID != f.ch.OrgID || id != f.ch.ID {
		return Channel{}, ErrNotFound
	}
	return f.ch, nil
}

func (f *fakeChannels) CreateChannel(_ context.Context, c Channel) (Channel, error) {
	c.ID = 5
	f.ch = c
	return c, nil
}

func (f *fakeChannels) InsertDeliveries(_ context.Context, ds []Delivery) error {
	f.rows = append(f.rows, ds...)
	return nil
}

// TestWebhookDelivery posts a signed webhook to an httptest server, checks the retry classification and that the
// production SSRF guard refuses the loopback receiver.
func TestWebhookDelivery(t *testing.T) {
	status := http.StatusOK
	var got *http.Request
	var body []byte
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got, body = r, nil
		body, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	}))
	defer ts.Close()
	tlsCfg := ts.Client().Transport.(*http.Transport).TLSClientConfig
	sealer, _ := iam.NewSealer(make([]byte, 32))
	store := &fakeChannels{}
	s := &Service{Store: store, Sealer: sealer, Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example",
		HTTP: egress.NewClient(5*time.Second, func(netip.Addr) bool { return true }, tlsCfg)}
	c, secret, err := s.NewChannel(t.Context(), 1, "#ops", KindWebhook, ts.URL+"/hook", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(secret, "whsec_") || c.Host != "127.0.0.1" {
		t.Fatalf("secret %q host %q", secret, c.Host)
	}

	d, err := s.TestChannel(t.Context(), c)
	if err != nil || d.Status != StatusSent {
		t.Fatalf("test delivery %+v %v", d, err)
	}
	sig := got.Header.Get("adnek-Signature")
	ts1, v1, _ := strings.Cut(strings.TrimPrefix(sig, "t="), ",v1=")
	if v1 != Sign([]byte(secret), ts1, body) || got.Header.Get("adnek-Event") != "alert.test" || got.Header.Get("adnek-Delivery") == "" {
		t.Errorf("signature %q event %q", sig, got.Header.Get("adnek-Event"))
	}

	pending := Delivery{OrgID: 1, ChannelID: &c.ID, Kind: KindWebhook, Payload: []byte(`{}`)}
	for code, wantRetry := range map[int]bool{500: true, 429: true, 404: false, 302: false} {
		status = code
		retry, err := s.deliver(t.Context(), pending)
		if err == nil || retry != wantRetry {
			t.Errorf("status %d: retry=%v err=%v", code, retry, err)
		}
	}
	status = http.StatusOK
	s.HTTP = egress.NewClient(5*time.Second, egress.PublicIP, tlsCfg)
	retry, err := s.deliver(t.Context(), pending)
	if err == nil || retry || !strings.Contains(err.Error(), "not public") || strings.Contains(err.Error(), "/hook") {
		t.Errorf("guarded loopback: retry=%v err=%v", retry, err)
	}
	if _, err := s.deliver(t.Context(), Delivery{OrgID: 1, Kind: KindEmail, Payload: []byte(`{}`), Target: "a@example.com"}); err == nil ||
		!strings.Contains(err.Error(), "ADNEK_SMTP_URL") {
		t.Errorf("email without SMTP: %v", err)
	}
}

// subjectMail records the message; like mail.SMTP it refuses line breaks in headers.
type subjectMail struct{ got mail.Message }

func (m *subjectMail) Send(_ context.Context, msg mail.Message) error {
	m.got = msg
	if strings.ContainsAny(msg.To+msg.Subject, "\r\n") {
		return mail.ErrHeaderInjection
	}
	return nil
}

// A line break in a report name (the subject) is flattened; one left in a header is permanent, not retried.
func TestEmailHeaderLineBreaks(t *testing.T) {
	m := &subjectMail{}
	s := &Service{Mail: m}
	payload, _ := json.Marshal(email{Subject: "Weekly report · Old\r\nname", Text: "x"})
	if retry, err := s.deliver(t.Context(), Delivery{Kind: KindEmail, Target: "a@example.com", Payload: payload}); err != nil || retry {
		t.Fatalf("subject with line break: retry=%v err=%v", retry, err)
	}
	if m.got.Subject != "Weekly report · Old  name" {
		t.Errorf("subject = %q", m.got.Subject)
	}
	if retry, err := s.deliver(t.Context(), Delivery{Kind: KindEmail, Target: "a@example.com\nBcc: b@example.com", Payload: payload}); err == nil || retry {
		t.Errorf("header injection: retry=%v err=%v, want a permanent failure", retry, err)
	}
}

// outbox serves due rows and records finished ones (sends run in parallel); the rest of the store is unused.
type outbox struct {
	Store
	mu              sync.Mutex
	due             []Delivery
	payload         []byte
	finished, loads int
}

func (o *outbox) PendingDeliveries(context.Context, time.Time, int) ([]Delivery, error) {
	return o.due, nil
}
func (o *outbox) FinishDelivery(context.Context, Delivery) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.finished++
	return nil
}
func (o *outbox) DeliveryPayload(context.Context, uint32, int64) ([]byte, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.loads++
	return o.payload, nil
}

type slowMail struct{ wait time.Duration }

func (m slowMail) Send(context.Context, mail.Message) error { time.Sleep(m.wait); return nil }

// One org's slow endpoint cannot hold the job: after deliverBudget no send starts, the rest stay due. Payloads are
// loaded per send, not with the batch.
func TestDeliverBudget(t *testing.T) {
	defer func(b time.Duration) { deliverBudget = b }(deliverBudget)
	deliverBudget = 50 * time.Millisecond
	store := &outbox{}
	store.payload, _ = json.Marshal(email{Subject: "s", Text: "x"})
	for range 20 {
		store.due = append(store.due, Delivery{OrgID: 1, Kind: KindEmail, Target: "a@example.com"})
	}
	s := &Service{Store: store, Mail: slowMail{wait: 40 * time.Millisecond}}
	sent, _, err := s.deliverPending(t.Context(), time.Now())
	if err != nil || sent == 0 || sent >= 20 || store.finished != sent || store.loads != sent {
		t.Errorf("sent %d of 20, finished %d, payloads loaded %d, err %v; want some but not all", sent, store.finished, store.loads, err)
	}
}
