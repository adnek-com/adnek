package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeGroups answers ErrorGroups with the groups of the current call (set per step) and records the queries.
type fakeGroups struct {
	groups  []semantic.ErrorGroup
	queries []semantic.ErrorGroupQuery
}

func (f *fakeGroups) list(_ context.Context, _, _ uint32, q semantic.ErrorGroupQuery) ([]semantic.ErrorGroup, error) {
	f.queries = append(f.queries, q)
	return f.groups, nil
}

func group(fp string, events uint64, isNew, regressed bool, state string) semantic.ErrorGroup {
	return semantic.ErrorGroup{Fingerprint: fp, Type: "TypeError", Message: "x of <b>" + fp + "</b>", Events: events, New: isNew,
		Regressed: regressed, State: state, LastRelease: "r2", StateSince: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}

// new_error_group: a message for every period with new or regressed groups (ignored ones never count), listing at most
// ten; no message for quiet periods and none when it stops holding.
func TestNewErrorGroupAlert(t *testing.T) {
	site := sites.Site{ID: 3, OrgID: 1, Name: "Shop", Timezone: "UTC"}
	fg := &fakeGroups{}
	store := &recordingStore{}
	s := &Service{Store: store, Users: fakeMembers{}, Sites: fakeMembers{}, Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example",
		ErrorGroups: fg.list}
	a := Alert{ID: 7, OrgID: 1, SiteID: 3, Name: "New errors", State: StateOK, Channels: Targets{MemberIDs: []int64{1, 2}},
		AlertRule: AlertRule{Metric: "exceptions", Period: PeriodHour, Condition: NewErrorGroup}}
	if err := ValidateRule(s.Catalog, a.AlertRule); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 13, 8, 15, 0, 0, time.UTC)
	step := func(now time.Time, groups []semantic.ErrorGroup, wantFired bool) []Delivery {
		t.Helper()
		fg.groups = groups
		n := len(store.evals)
		ok, err := s.evaluateAlert(t.Context(), a, site, now)
		if err != nil || !ok {
			t.Fatalf("%v: evaluated %v, %v", now, ok, err)
		}
		e, ds := store.evals[n], store.ds[n]
		a.State, a.LastPeriod = e.State, &e.Period
		if wantFired != (len(ds) > 0) || wantFired && ds[0].Event != EventFired {
			t.Fatalf("%v: deliveries %+v, want fired %v", now, ds, wantFired)
		}
		return ds
	}
	var many []semantic.ErrorGroup
	for i := range 12 {
		many = append(many, group(fmt.Sprintf("%016x", i), uint64(20-i), true, false, sites.ErrorOpen))
	}
	many = append(many, group("ffffffffffffffff", 99, true, false, sites.ErrorIgnored), group("eeeeeeeeeeeeeeee", 5, false, false, sites.ErrorOpen))
	ds := step(t0, many, true)
	if q := fg.queries[0]; !q.From.Equal(time.Date(2026, 12, 13, 7, 0, 0, 0, time.UTC)) || !q.To.Equal(time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)) || q.State != "all" {
		t.Errorf("query %+v: the last complete hour, every state", q)
	}
	var en, de email
	_ = json.Unmarshal(ds[0].Payload, &en)
	_ = json.Unmarshal(ds[1].Payload, &de)
	if en.Subject != "New errors on Shop" || !strings.Contains(en.Text, "New error groups, ") || !strings.Contains(en.Text, ": 12\n") ||
		!strings.Contains(en.Text, "- TypeError: x of <b>0000000000000000</b> · 20 events · new") || !strings.Contains(en.Text, "and 2 more error groups") ||
		strings.Contains(en.Text, "ffffffffffffffff") || strings.Contains(en.Text, "eeeeeeeeeeeeeeee") || strings.Contains(en.Text, "0000000000000a") {
		t.Errorf("email %q\n%s", en.Subject, en.Text)
	}
	if !strings.Contains(en.HTML, "x of &lt;b&gt;0000000000000000&lt;/b&gt;") || strings.Contains(en.HTML, "<b>0000") {
		t.Error("the message is not escaped in the HTML email")
	}
	if de.Subject != "Neue Fehler auf Shop" || !strings.Contains(de.Text, "und 2 weitere Fehlergruppen") || !strings.Contains(de.Text, "20 Ereignisse · neu") {
		t.Errorf("German email %q\n%s", de.Subject, de.Text)
	}
	// The next hour with a regression notifies again; a quiet hour stays silent (nothing to resolve).
	step(t0.Add(time.Hour), []semantic.ErrorGroup{group("aaaaaaaaaaaaaaaa", 1, false, true, sites.ErrorRegressed)}, true)
	step(t0.Add(2*time.Hour), []semantic.ErrorGroup{group("bbbbbbbbbbbbbbbb", 3, false, false, sites.ErrorOpen)}, false)
	if a.State != StateOK {
		t.Errorf("state after a quiet hour: %s", a.State)
	}
	step(t0.Add(3*time.Hour), []semantic.ErrorGroup{group("cccccccccccccccc", 3, true, false, sites.ErrorIgnored)}, false)

	// Rendering for channels: Slack and Teams escape the untrusted text, webhooks carry the list.
	n := s.alertNotice(t.Context(), a, site, EventFired, Window{t0, t0.Add(time.Hour)}, 1, verdict{holds: true,
		groups: []semantic.ErrorGroup{group("aaaaaaaaaaaaaaaa", 1, false, true, sites.ErrorRegressed)}}, time.UTC, "en")
	var slack map[string]string
	_ = json.Unmarshal(n.slack(), &slack)
	if !strings.Contains(slack["text"], "• TypeError: x of &lt;b&gt;aaaaaaaaaaaaaaaa&lt;/b&gt; · 1 event · back after being resolved") {
		t.Errorf("slack %q", slack["text"])
	}
	if teams := string(n.teams()); !strings.Contains(teams, `x of \\\u003cb\\\u003eaaaa`) || !strings.Contains(teams, "back after being resolved") {
		t.Errorf("teams %s", teams)
	}
	var p WebhookPayload
	if err := json.Unmarshal(n.webhook(t0), &p); err != nil || len(p.ErrorGroups) != 1 || p.ErrorGroups[0].Kind != "regressed" ||
		p.Alert.Condition != NewErrorGroup || p.Value != 1 {
		t.Errorf("webhook %+v %v", p, err)
	}
	if err := ValidateRule(s.Catalog, AlertRule{Metric: "exceptions", Period: PeriodDay, Condition: NewErrorGroup, Filter: "country==DE"}); err == nil {
		t.Error("a filter was accepted")
	}
	if pv, err := s.PreviewAlert(t.Context(), site, a.AlertRule); err != nil || len(pv.Points) != 0 {
		t.Errorf("preview %+v %v", pv, err)
	}
}

// error_group webhooks: the job posts new and regressed groups (not ignored or old ones) once each, even though
// consecutive scans overlap, and scans at most every errorScanEvery.
func TestErrorGroupWebhooks(t *testing.T) {
	now := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	ev := &fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 3, Events: []string{EventErrorGroup}, ChannelKind: KindWebhook, ChannelName: "hook"},
		{ID: 2, OrgID: 1, SiteID: 3, Events: []string{EventGoal}, ChannelKind: KindSlack, ChannelName: "#goals"},
	}}
	fg := &fakeGroups{groups: []semantic.ErrorGroup{
		group("aaaaaaaaaaaaaaaa", 2, true, false, sites.ErrorOpen), group("bbbbbbbbbbbbbbbb", 1, false, true, sites.ErrorRegressed),
		group("cccccccccccccccc", 4, true, false, sites.ErrorIgnored), group("dddddddddddddddd", 9, false, false, sites.ErrorOpen),
	}}
	s := &Service{Events: ev, Sites: fakeMembers{}, ErrorGroups: fg.list, BaseURL: "https://adnek.example", Now: func() time.Time { return now }}
	for _, at := range []time.Time{now, now.Add(time.Minute), now.Add(errorScanEvery)} {
		if err := s.errorGroupEvents(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	if len(fg.queries) != 2 || !fg.queries[0].From.Equal(now.Add(-errorScanWindow)) {
		t.Errorf("queries %+v: two scans of the last hour", fg.queries)
	}
	if len(ev.rows) != 2 {
		t.Fatalf("deliveries %+v, want one new and one regressed", ev.rows)
	}
	var p EventPayload
	if err := json.Unmarshal(ev.rows[0].Payload, &p); err != nil || p.Type != "error_group.new" || p.ErrorGroup == nil ||
		p.ErrorGroup.Fingerprint != "aaaaaaaaaaaaaaaa" || ev.rows[0].Event != EventErrorGroup || *ev.rows[0].WebhookID != 1 {
		t.Errorf("new: %+v %v", p, err)
	}
	if err := json.Unmarshal(ev.rows[1].Payload, &p); err != nil || p.Type != "error_group.regressed" || p.ErrorGroup.State != sites.ErrorRegressed {
		t.Errorf("regressed: %+v %v", p, err)
	}
	o := occurrence{lang: "de", Site: sites.Site{Name: "Shop"}, Error: &fg.groups[1], URL: "https://adnek.example/sites/3"}
	var sl map[string]string
	_ = json.Unmarshal(o.slack(), &sl)
	if text := sl["text"]; !strings.Contains(text, "Fehler ist zurück: TypeError") || !strings.Contains(text, "Meldung: x of &lt;b&gt;") {
		t.Errorf("slack %s", text)
	}
}

// A group back after semantic.ErrorSilenceDays posts error_group.new again, once per return, also when its only
// exception before the silence was the one its first new post was keyed by.
func TestErrorGroupWebhookReturn(t *testing.T) {
	now := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	ev := &fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 3, Events: []string{EventErrorGroup}, ChannelKind: KindWebhook, ChannelName: "hook"},
	}}
	first := now.AddDate(0, 0, -30)
	g := group("aaaaaaaaaaaaaaaa", 1, true, false, sites.ErrorOpen)
	g.FirstSeen = first
	fg := &fakeGroups{groups: []semantic.ErrorGroup{g}}
	s := &Service{Events: ev, Sites: fakeMembers{}, ErrorGroups: fg.list, BaseURL: "https://adnek.example", Now: func() time.Time { return now }}
	scan := func(at time.Time) {
		t.Helper()
		if err := s.errorGroupEvents(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	scan(now.AddDate(0, 0, -30)) // new
	g.Returned = first           // back after 30 silent days
	fg.groups = []semantic.ErrorGroup{g}
	scan(now)
	scan(now.Add(errorScanEvery)) // the next scan still sees the return: no second post
	if len(ev.rows) != 2 {
		t.Fatalf("deliveries %+v, want the first post and one for the return", ev.rows)
	}
	var p EventPayload
	if err := json.Unmarshal(ev.rows[1].Payload, &p); err != nil || p.Type != "error_group.new" {
		t.Errorf("return: %+v %v", p, err)
	}
}

// A burst over errorScanMax is not lost: groups an earlier scan queued do not count, so the next scan posts the rest,
// and the webhook's hourly cap applies (drop marker) as for browser events. Later scans do not offer the dropped groups
// again, so the marker counts each drop once (OUT-9).
func TestErrorGroupWebhookBurst(t *testing.T) {
	now := time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)
	ev := &fakeCapped{fakeEvents: fakeEvents{keys: map[string]bool{}, hooks: []EventWebhook{
		{ID: 1, OrgID: 1, SiteID: 3, Events: []string{EventErrorGroup}, ChannelKind: KindWebhook, ChannelName: "hook"},
	}}}
	fg := &fakeGroups{}
	for i := range errorScanMax + 5 {
		fg.groups = append(fg.groups, group(fmt.Sprintf("%016d", i), 1, true, false, sites.ErrorOpen))
	}
	s := &Service{Events: ev, Sites: fakeMembers{}, ErrorGroups: fg.list, BaseURL: "https://adnek.example",
		WebhookMaxPerHour: errorScanMax + 2}
	for _, at := range []time.Time{now, now.Add(errorScanEvery), now.Add(2 * errorScanEvery), now.Add(3 * errorScanEvery)} {
		if err := s.errorGroupEvents(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	if len(ev.rows) != errorScanMax+2 || len(ev.dropped) != 1 || ev.dropped[0].Attempts != 3 {
		t.Errorf("rows %d, markers %+v; want %d rows and one marker of 3", len(ev.rows), ev.dropped, errorScanMax+2)
	}
}
