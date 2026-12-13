package notify

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeMembers are recipients in English and German with stats:read on org 1, and one site.
type fakeMembers struct{}

func (fakeMembers) UserByID(_ context.Context, id int64) (iam.User, error) {
	now := time.Now()
	u := iam.User{ID: id, Email: "en@example.com", EmailVerifiedAt: &now, Status: "active", Locale: "en-GB"}
	if id == 2 {
		u.Email, u.Locale = "de@example.com", "de"
	}
	return u, nil
}

func (fakeMembers) UserGrants(context.Context, int64) (authz.Grants, map[uint32]authz.OrgPolicy, error) {
	return authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleViewer}}}, nil, nil
}

func (fakeMembers) SitesByIDs(context.Context, []uint32) ([]sites.Site, error) {
	return []sites.Site{{ID: 3, OrgID: 1, Name: "Shop", Timezone: "Europe/Berlin", Currency: "EUR"}}, nil
}

func TestGermanAlert(t *testing.T) {
	site := sites.Site{ID: 3, OrgID: 1, Name: "Shop", Domain: "shop.example", Currency: "EUR"}
	a := Alert{ID: 9, OrgID: 1, SiteID: 3, Name: "Wenig Besuche", AlertRule: AlertRule{Metric: "visits", Period: PeriodDay, Condition: Below, Threshold: 1000},
		Channels: Targets{MemberIDs: []int64{1, 2}, ChannelIDs: []int64{5}}}
	store := &fakeChannels{ch: Channel{ID: 5, OrgID: 1, Name: "#ops", Kind: KindSlack, Language: "de"}}
	s := &Service{Store: store, Users: fakeMembers{}, Sites: fakeMembers{}, Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example"}
	w := Window{time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC), time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)}
	notice := func(lang string) notice {
		prev := 1234.5
		return s.alertNotice(t.Context(), a, site, EventFired, w, 870.5, verdict{prev: &prev}, time.UTC, lang)
	}

	m, err := notice("de").email()
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Alarm: Besuche unter 1.000 pro Tag auf Shop" {
		t.Errorf("subject %q", m.Subject)
	}
	for _, want := range []string{`lang="de"`, "Alarm ausgelöst", "Besuche · Mi., 09.12.2026", "870,50", "Schwellenwert 1.000",
		"Vortag: 1.234,50", "▼ 29 %", "Bericht für Shop öffnen", "In den Einstellungen ändern oder abbestellen",
		"Empfänger des Alarms „Wenig Besuche“"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("German HTML lacks %q", want)
		}
	}
	for _, en := range []string{"Previous", "Open the report", "Threshold", "You get"} {
		if strings.Contains(m.HTML, en) || strings.Contains(m.Text, en) {
			t.Errorf("German email contains English %q", en)
		}
	}
	if out := os.Getenv("ADNEK_EMAIL_OUT"); out != "" { // screenshots: go test -run TestGermanAlert with ADNEK_EMAIL_OUT=dir
		_ = os.WriteFile(out+"/alert-de.html", []byte(m.HTML), 0o644)
	}

	// Each member gets their own language, the channel its configured one.
	ds, err := s.alertDeliveries(t.Context(), a, site, EventFired, notice, time.Now())
	if err != nil || len(ds) != 3 {
		t.Fatalf("deliveries %v %v", ds, err)
	}
	var en, de email
	_ = json.Unmarshal(ds[0].Payload, &en)
	_ = json.Unmarshal(ds[1].Payload, &de)
	if !strings.HasPrefix(en.Subject, "Alert: Visits below 1,000 per day") || !strings.HasPrefix(de.Subject, "Alarm: Besuche") {
		t.Errorf("subjects %q / %q", en.Subject, de.Subject)
	}
	var slack map[string]string
	if err := json.Unmarshal(ds[2].Payload, &slack); err != nil || !strings.Contains(slack["text"], "|Bericht öffnen>") {
		t.Errorf("slack %v %v", slack, err)
	}

	// Change rules read in German too.
	l := labels{cat: s.Catalog, goals: map[int64]string{7: "Anmeldung"}, lang: "de"}
	if got := ruleText(l, AlertRule{Metric: "bounce_rate", Period: PeriodWeek, Condition: ChangePctUp, Threshold: 5.5}, "EUR"); got != "Absprungrate um 5,5 pp höher als in der Vorwoche" {
		t.Errorf("rule %q", got)
	}
	for _, keys := range ruleKeys {
		for _, k := range keys {
			if i18n.T("de", k) == k {
				t.Errorf("no German for rule %q", k)
			}
		}
	}
	if got := formatValue("de", 75, semantic.UnitSeconds, ""); got != "1 Min. 15 s" {
		t.Errorf("duration %q", got)
	}
}

func TestGermanReport(t *testing.T) {
	r := &fakeRunner{}
	s := &Service{Runner: r, Sites: fakeMembers{}, Catalog: semantic.DefaultCatalog(), BaseURL: "https://adnek.example",
		Now: func() time.Time { return time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC) }}
	rep := Report{OrgID: 1, ReportFields: ReportFields{Name: "Woche", SiteIDs: []uint32{3}, Period: Weekly, PDF: true, Sections: []Section{
		{Kind: "kpis", Metrics: []string{"visitors", "bounce_rate"}}, {Kind: "top", Dimension: "country", Metrics: []string{"visits"}}}}}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	week := Window{time.Date(2026, 11, 30, 0, 0, 0, 0, berlin), time.Date(2026, 12, 7, 0, 0, 0, 0, berlin)}
	v, err := s.renderReport(t.Context(), rep, week, berlin, "de")
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.reportEmail("Acme", rep, v)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Wochenbericht: 30.11.–06.12.2026", "Veränderungen im Vergleich mit der Vorwoche (23.–29.11.2026).",
		"Kennzahlen", "Besucher", "Absprungrate", "Top Land", "Anteil", "75,0 %", "Metrik"} {
		if !strings.Contains(m.HTML, want) {
			t.Errorf("German report lacks %q", want)
		}
	}
	if m.Subject != "Wochenbericht: 30.11.–06.12.2026 · Woche" || len(m.Attachments) != 1 {
		t.Errorf("subject %q, %d attachments", m.Subject, len(m.Attachments))
	}
}
