package notify

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeRunner answers series, top lists and key figures; it records the queries.
type fakeRunner struct{ qs []semantic.Query }

func (f *fakeRunner) Run(_ context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	f.qs = append(f.qs, q)
	if s.VisitorLevel {
		return nil, errors.New("visitor scope")
	}
	switch {
	case q.Interval != "":
		return &semantic.Result{Rows: [][]any{{q.From, uint64(40)}, {q.To, uint64(60)}}}, nil
	case len(q.Dimensions) > 0:
		return &semantic.Result{Rows: [][]any{{"/pricing", uint64(30)}, {"/docs", uint64(10)}}, Totals: map[string]any{q.Metrics[0]: uint64(40)}}, nil
	}
	row := make([]any, len(q.Metrics))
	for i := range row {
		row[i] = 100.0
	}
	return &semantic.Result{Rows: [][]any{row}}, nil
}

func TestSitePDF(t *testing.T) {
	r := &fakeRunner{}
	s := &Service{Runner: r, Catalog: semantic.DefaultCatalog(), Now: func() time.Time { return time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC) }}
	site := sites.Site{ID: 1, OrgID: 1, Name: "Shop", Timezone: "Europe/Berlin", Currency: "EUR"}
	req := PDFRequest{Title: "Pages", From: "2026-11-01", To: "2026-11-30",
		Filters: []semantic.Filter{{Dimension: "country", Op: "eq", Values: []string{"DE"}}},
		Blocks: []PDFBlock{{Kind: "kpis", Metrics: []string{"visitors", "bounce_rate"}}, {Kind: "chart", Metrics: []string{"visitors"}},
			{Kind: "top", Metrics: []string{"visitors"}, Dimension: "page", Limit: 50}}}
	b, err := s.SitePDF(context.Background(), site, req, "")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(b, []byte("%PDF-")) {
		t.Fatal("not a PDF")
	}
	// kpis (current + previous), chart (current + previous), top: the previous period is the 30 days before.
	if len(r.qs) != 5 || r.qs[1].From != "2026-10-02" || r.qs[1].To != "2026-10-31" || r.qs[2].Interval != "day" ||
		r.qs[0].Timezone != "Europe/Berlin" || len(r.qs[4].Filters) != 1 {
		t.Fatalf("queries %+v", r.qs)
	}
	visitorDim := ""
	for _, d := range s.Catalog.Dimensions() {
		if d.Sensitivity == semantic.SensitivityVisitor {
			visitorDim = d.ID
		}
	}
	if visitorDim == "" {
		t.Fatal("the catalog has no visitor-level dimension")
	}
	for name, bad := range map[string]PDFRequest{
		"visitor dimension": {Title: "x", From: "2026-11-01", To: "2026-11-30", Blocks: []PDFBlock{{Kind: "top", Metrics: []string{"visits"}, Dimension: visitorDim}}},
		"visitor filter":    {Title: "x", From: "2026-11-01", To: "2026-11-30", Filters: []semantic.Filter{{Dimension: visitorDim, Op: "eq", Values: []string{"1"}}}, Blocks: req.Blocks},
		"two chart metrics": {Title: "x", From: "2026-11-01", To: "2026-11-30", Blocks: []PDFBlock{{Kind: "chart", Metrics: []string{"visits", "visitors"}}}},
		"reversed range":    {Title: "x", From: "2026-11-30", To: "2026-11-01", Blocks: req.Blocks},
		"half a comparison": {Title: "x", From: "2026-11-01", To: "2026-11-30", CompareFrom: "2026-10-01", Blocks: req.Blocks},
	} {
		if _, err := s.SitePDF(context.Background(), site, bad, ""); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A custom comparison (here last year's November, one day shorter) replaces the default.
	r.qs = nil
	req.CompareFrom, req.CompareTo = "2025-11-02", "2025-11-30"
	if _, err := s.SitePDF(context.Background(), site, req, ""); err != nil {
		t.Fatal(err)
	}
	if r.qs[1].From != "2025-11-02" || r.qs[1].To != "2025-11-30" || r.qs[3].From != "2025-11-02" {
		t.Fatalf("compared queries %+v", r.qs)
	}
}

func TestReportPDFAttachment(t *testing.T) {
	s := &Service{BaseURL: "https://adnek.example"}
	v := reportView{Lang: "en", Name: "Weekly", Title: "Weekly report: 30 Nov – 6 Dec 2026", Compare: "the previous week",
		Sites: []siteView{{Name: "Shop", Sections: []sectionView{
			{Title: "Key figures", Rows: [][]cell{{{Text: "Visits"}, {Text: "1,200"}, {Text: "▲ 12 %", Tone: "good"}}}},
			{Title: "Top pages", Error: "could not be computed"},
		}}, {Name: "Blog"}}}
	r := Report{ReportFields: ReportFields{Name: "Weekly", PDF: true, Sections: []Section{{Kind: "kpis"}, {Kind: "top"}}}}
	m, err := s.reportEmail("Acme", r, v)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Attachments) != 1 || m.Attachments[0].Name != "weekly.pdf" || !bytes.HasPrefix(m.Attachments[0].Data, []byte("%PDF-")) {
		t.Fatalf("attachments %+v", m.Attachments)
	}
}

// groupSites knows group 9 with the members 1 and 2.
type groupSites struct{}

func (groupSites) GroupsByIDs(_ context.Context, ids []uint32) (map[uint32][]uint32, error) {
	if slices.Contains(ids, 9) {
		return map[uint32][]uint32{9: {1, 2}}, nil
	}
	return nil, nil
}

func (groupSites) SitesByIDs(_ context.Context, ids []uint32) ([]sites.Site, error) {
	var out []sites.Site
	for _, id := range ids {
		out = append(out, sites.Site{ID: id, OrgID: 1, Timezone: "UTC"})
	}
	return out, nil
}

// scopeRunner records the sites of every scope.
type scopeRunner struct {
	fakeRunner
	scopes [][]uint32
}

func (r *scopeRunner) Run(ctx context.Context, s semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	r.scopes = append(r.scopes, s.SiteIDs)
	return r.fakeRunner.Run(ctx, s, q)
}

// A group has no events of its own: PDFs and alerts query its members, as REST does (not zeros for the group id).
func TestGroupQueriesMembers(t *testing.T) {
	r := &scopeRunner{}
	s := &Service{Runner: r, Groups: groupSites{}, Sites: groupSites{}, Catalog: semantic.DefaultCatalog()}
	group := sites.Site{ID: 9, OrgID: 1, Name: "All", Kind: sites.KindGroup, Timezone: "UTC"}
	req := PDFRequest{Title: "Group", From: "2026-11-01", To: "2026-11-30", Blocks: []PDFBlock{{Kind: "kpis", Metrics: []string{"visitors"}},
		{Kind: "chart", Metrics: []string{"visitors"}}, {Kind: "top", Metrics: []string{"visitors"}, Dimension: "page"}}}
	if _, err := s.SitePDF(t.Context(), group, req, ""); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	if _, _, err := s.series(t.Context(), group, AlertRule{Metric: "visitors", Period: PeriodDay}, from, from.AddDate(0, 0, 7), time.UTC); err != nil {
		t.Fatal(err)
	}
	if len(r.qs) != 6 {
		t.Fatalf("%d queries", len(r.qs))
	}
	for i, q := range r.qs {
		if !slices.Equal(q.SiteIDs, []uint32{1, 2}) || !slices.Equal(r.scopes[i], []uint32{1, 2}) {
			t.Errorf("query %d: sites %v, scope %v; want the members 1 and 2", i, q.SiteIDs, r.scopes[i])
		}
	}
}
