package mcpserver

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeSegments []sites.Segment

func (f fakeSegments) ListSegments(_ context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Segment, error) {
	var out []sites.Segment
	for _, s := range f {
		if s.OrgID == orgID && (s.SiteID == nil || *s.SiteID == siteID) && (s.Visibility == sites.SegmentOrg || s.OwnedBy(o)) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f fakeSegments) GetSegment(_ context.Context, _ uint32, id int64) (sites.Segment, error) {
	for _, s := range f {
		if s.ID == id {
			return s, nil
		}
	}
	return sites.Segment{}, sites.ErrSegmentNotFound
}

type recordingEngine struct{ q semantic.Query }

func (e *recordingEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.q = q
	return &semantic.Result{Columns: []semantic.Column{{ID: "visitors", Kind: "metric", Type: "number"}}, Rows: [][]any{{1}}}, nil
}

func TestSegmentTools(t *testing.T) {
	site := func(id uint32) *uint32 { return &id }
	segs := fakeSegments{
		{ID: 1, OrgID: 1, SiteID: site(1), Name: "Germany", Filter: "country==DE", Visibility: sites.SegmentOrg},
		{ID: 2, OrgID: 1, Name: "Theirs", Filter: "country==FR", Visibility: sites.SegmentPrivate, Owner: sites.Owner{ServiceAccountID: 6}},
		{ID: 3, OrgID: 1, Name: "Mine", Filter: "device_type==mobile,device_type==tablet", Visibility: sites.SegmentPrivate, Owner: sites.Owner{ServiceAccountID: 5}},
		{ID: 4, OrgID: 2, Name: "Other org", Filter: "country==AT", Visibility: sites.SegmentOrg},
		{ID: 5, OrgID: 1, SiteID: site(3), Name: "Site C only", Filter: "country==IT", Visibility: sites.SegmentOrg},
	}
	eng := &recordingEngine{}
	s := fakeSites{1: {{ID: 1, OrgID: 1}, {ID: 3, OrgID: 1}}, 2: {{ID: 2, OrgID: 2}}}
	srv := httptest.NewServer(Handler(Options{Sites: s, Engine: eng, Auth: testAuth, Version: "test", Segments: segs}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "org1")

	res, text := call(t, cs, "list_segments", map[string]any{"site_id": 1})
	var out SegmentsOutput
	if err := json.Unmarshal([]byte(text), &out); res.IsError || err != nil || len(out.Segments) != 2 ||
		out.Segments[0].Name != "Germany" || out.Segments[1].Name != "Mine" ||
		!reflect.DeepEqual(out.Segments[1].Filters, []semantic.Filter{{Dimension: "device_type", Op: "in", Values: []string{"mobile", "tablet"}}}) {
		t.Fatalf("list_segments = %v %s (%v)", res.IsError, text, err)
	}
	if res, text = call(t, cs, "list_segments", map[string]any{"site_id": 2}); !res.IsError || !strings.Contains(text, "not found") {
		t.Errorf("foreign site: isError=%v %s", res.IsError, text)
	}

	q := map[string]any{"site_ids": []int{1}, "from": "2026-11-01", "to": "2026-11-30", "metrics": []string{"visitors"},
		"filters": []map[string]any{{"dimension": "channel", "op": "eq", "values": []string{"search"}}}, "segment_id": 1}
	if res, text = call(t, cs, "query", q); res.IsError {
		t.Fatalf("query with segment: %s", text)
	}
	want := []semantic.Filter{{Dimension: "channel", Op: "eq", Values: []string{"search"}}, {Dimension: "country", Op: "eq", Values: []string{"DE"}}}
	if !reflect.DeepEqual(eng.q.Filters, want) {
		t.Errorf("filters = %+v, want %+v", eng.q.Filters, want)
	}
	for _, id := range []int{2, 4, 5, 999} { // another's private, another org, a site not queried, unknown
		q["segment_id"] = id
		if res, text = call(t, cs, "query", q); !res.IsError || !strings.Contains(text, "not found") {
			t.Errorf("segment %d: isError=%v %s", id, res.IsError, text)
		}
	}
	q["segment_id"] = 3
	if res, text = call(t, cs, "query", q); res.IsError || len(eng.q.Filters) != 2 || eng.q.Filters[1].Op != "in" {
		t.Errorf("own private all-sites segment: %v %s %+v", res.IsError, text, eng.q.Filters)
	}
}
