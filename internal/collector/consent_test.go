package collector

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

// consent_mode: required drops events without consent; cookieless never keeps the tracker's visitor id.
func TestConsentMode(t *testing.T) {
	with := func(mode string) *sites.Privacy {
		p := sites.DefaultPrivacy()
		p.ConsentMode = mode
		return &p
	}
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Privacy: with(sites.ConsentRequired)}, 2: {ID: 2, OrgID: 9, Privacy: with(sites.ConsentCookieless)},
			3: {ID: 3, OrgID: 9, Privacy: with(sites.ConsentOptional)}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).Routes(mux)
	post := func(site, consent string) {
		t.Helper()
		body := `{"site":` + site + `,"type":"pageview","url":"https://a.de/","consent":` + consent + `,"vid":"00000000000000c8"}`
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(body))
		req.RemoteAddr, req.Header["User-Agent"] = "198.51.100.1:1", []string{chromeUA}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status %d %s", rec.Code, rec.Body)
		}
	}
	post("1", "false")
	if len(pub.evs) != 0 {
		t.Fatal("required: an event without consent was published")
	}
	post("1", "true")
	post("2", "true")
	post("3", "true")
	if len(pub.evs) != 3 {
		t.Fatalf("published %d events, want 3", len(pub.evs))
	}
	if e := pub.evs[0]; !e.Consent || e.VisitorID != 0xc8 {
		t.Errorf("required + consent: %+v", e)
	}
	if e := pub.evs[1]; e.Consent || e.VisitorID == 0xc8 {
		t.Errorf("cookieless kept the consent id: consent=%v vid=%x", e.Consent, e.VisitorID)
	}
	if e := pub.evs[2]; !e.Consent || e.VisitorID != 0xc8 {
		t.Errorf("optional + consent: %+v", e)
	}
}
