package collector

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

func TestHeatmapEvents(t *testing.T) {
	required := sites.DefaultPrivacy()
	required.ConsentMode = sites.ConsentRequired
	pub := &fakePub{}
	mux := http.NewServeMux()
	New(Options{
		Sites: fakeSites{1: {ID: 1, OrgID: 9, Features: "heatmaps"}, 2: {ID: 2, OrgID: 9, Features: "behavior"},
			3: {ID: 3, OrgID: 9, Features: "heatmaps", Privacy: &required}},
		Salts: &fakeSalts{}, Publisher: pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}).Routes(mux)
	post := func(body string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/event", strings.NewReader(body))
		req.RemoteAddr, req.Header["User-Agent"] = "198.51.100.1:1", []string{chromeUA}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec.Code
	}
	hm := `"hm":{"w":800,"c":[["#buy>a",25,50,333,1200]],"m":[[330,400,2]],"s":[0,40]}`
	if c := post(`{"site":1,"type":"heatmap","url":"https://a.de/p?q=secret#x","ref":"https://r.de/","consent":true,"vid":"00000000000000c8",` + hm + `}`); c != http.StatusAccepted {
		t.Fatalf("status %d", c)
	}
	if len(pub.evs) != 1 {
		t.Fatalf("published %d events, want 1", len(pub.evs))
	}
	e := pub.evs[0]
	want := &event.Heatmap{Device: event.DeviceTablet,
		Clicks:    []event.HeatmapPoint{{Selector: "#buy>a", X: 25, Y: 50, PX: 333, PY: 1200}},
		Moves:     []event.HeatmapPoint{{PX: 330, PY: 400, N: 2}},
		ReachFrom: 0, ReachTo: 40}
	if !reflect.DeepEqual(e.Heatmap, want) || e.URL != "https://a.de/p" {
		t.Errorf("heatmap %+v url %q", e.Heatmap, e.URL)
	}
	if e.VisitorID != 0 || e.IP != "" || e.UserAgent != "" || e.Referrer != "" || e.Consent || e.Props != nil {
		t.Errorf("a heatmap event carries visitor data: %+v", e)
	}

	// The feature is off (stale snippet), or consent is required and missing: dropped.
	post(`{"site":2,"type":"heatmap","url":"https://a.de/",` + hm + `}`)
	post(`{"site":3,"type":"heatmap","url":"https://a.de/",` + hm + `}`)
	if len(pub.evs) != 1 {
		t.Fatalf("published %d events, want 1", len(pub.evs))
	}

	for _, bad := range []string{
		`"hm":{"w":0}`,                         // no viewport
		`"hm":{"w":800,"c":[["",1,2,3,4]]}`,    // no selector
		`"hm":{"w":800,"c":[["a",101,2,3,4]]}`, // x beyond the element
		`"hm":{"w":800,"c":[["a",1,2,3]]}`,     // short click
		`"hm":{"w":800,"m":[[1001,2,1]]}`,      // page x beyond the width
		`"hm":{"w":800,"s":[40,40]}`,           // no reach step
		`"hm":{"w":800,"c":[["a",1.5,2,3,4]]}`, // not a whole number
	} {
		if c := post(`{"site":1,"type":"heatmap","url":"https://a.de/",` + bad + `}`); c != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", bad, c)
		}
	}
}

func TestHeatmapDevice(t *testing.T) {
	for w, want := range map[int]string{390: "mobile", 767: "mobile", 768: "tablet", 1023: "tablet", 1024: "desktop", 2560: "desktop"} {
		if got := event.HeatmapDevice(w); got != want {
			t.Errorf("HeatmapDevice(%d) = %s, want %s", w, got, want)
		}
	}
}
