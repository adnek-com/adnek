package mcpserver

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// reportEngine records the scope and query of the last run.
type reportEngine struct {
	mu    sync.Mutex
	scope semantic.Scope
	q     semantic.Query
}

func (e *reportEngine) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scope, e.q = s, q
	return &semantic.Result{Columns: []semantic.Column{{ID: "page", Kind: "dimension", Type: "string"}, {ID: "visitors", Kind: "metric", Type: "number"}},
		Rows: [][]any{{"/a", 3}}}, nil
}

// TestRunSavedReport: run_saved_report runs a saved report's query with the caller's own access: its sites, the data
// classes it may read and the reports it may see.
func TestRunSavedReport(t *testing.T) {
	eng := &reportEngine{}
	o, d := withWrites(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, Name: "Shop", Timezone: "Europe/Berlin"}}}, Engine: eng,
		Auth: auth.New(writeVerifier{}, nil)})
	srv := httptest.NewServer(Handler(o))
	t.Cleanup(srv.Close)
	ctx := t.Context()
	shared, _ := d.cfg.CreateCustomReport(ctx, sites.CustomReport{OrgID: 1, SiteID: 1, Name: "German pages", Visibility: sites.SegmentOrg,
		Definition: sites.ReportDefinition{Metrics: []string{"visitors"}, Dimensions: []string{"page"}, Filter: "country==DE",
			SortField: "visitors", SortDesc: true, Limit: 10}})
	theirs, _ := d.cfg.CreateCustomReport(ctx, sites.CustomReport{OrgID: 1, SiteID: 1, Name: "Mine", Visibility: sites.SegmentPrivate,
		Owner: sites.Owner{UserID: 8}, Definition: sites.ReportDefinition{Metrics: []string{"visitors"}}})
	args := map[string]any{"site_id": 1, "id": shared.ID, "from": "2026-03-01", "to": "2026-03-31"}

	res, text := call(t, connect(t, srv.URL, "reports"), "run_saved_report", args) // the read-only ceiling suffices
	if res.IsError || !strings.Contains(text, `"/a"`) {
		t.Fatalf("run_saved_report = %s", text)
	}
	q := eng.q
	if !slices.Equal(q.Metrics, []string{"visitors"}) || !slices.Equal(q.Dimensions, []string{"page"}) || q.Timezone != "Europe/Berlin" ||
		len(q.Filters) != 1 || q.Filters[0].Dimension != "country" || q.Sort[0] != (semantic.Sort{Field: "visitors", Desc: true}) ||
		q.Limit != 11 || q.From != "2026-03-01" {
		t.Errorf("query = %+v", q)
	}
	if _, text := call(t, connect(t, srv.URL, "nocommerce"), "run_saved_report", args); !slices.Contains(eng.scope.DeniedClasses, semantic.ClassCommerce) {
		t.Errorf("denied classes = %v (%s)", eng.scope.DeniedClasses, text)
	}
	for name, a := range map[string]map[string]any{
		"another person's private report": with(args, "id", theirs.ID),
		"another site":                    with(args, "site_id", 2),
	} {
		if res, text := call(t, connect(t, srv.URL, "pat"), "run_saved_report", a); !res.IsError || !strings.Contains(text, "not found") {
			t.Errorf("%s: %v %s", name, res.IsError, text)
		}
	}
}
