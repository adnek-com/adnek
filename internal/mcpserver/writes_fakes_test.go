package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/approval"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// In-memory stores of the write machinery for unit tests; the Postgres ones are tested in internal/storage/postgres.

type memWrites struct {
	mu sync.Mutex
	m  map[string]approval.WriteRef
}

func (s *memWrites) key(w approval.WriteRef) string {
	b, _ := json.Marshal([]any{w.OrgID, w.CredType, w.CredID, w.Ref})
	return string(b)
}

func (s *memWrites) ClaimMCPWrite(_ context.Context, w approval.WriteRef) (approval.WriteRef, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]approval.WriteRef{}
	}
	if old, ok := s.m[s.key(w)]; ok {
		return old, false, nil
	}
	s.m[s.key(w)] = w
	return w, true, nil
}

func (s *memWrites) FinishMCPWrite(_ context.Context, w approval.WriteRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[s.key(w)] = w
	return nil
}

func (s *memWrites) ReleaseMCPWrite(_ context.Context, w approval.WriteRef) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m[s.key(w)].Result == nil {
		delete(s.m, s.key(w))
	}
	return nil
}

type memApprovals struct {
	mu   sync.Mutex
	list []approval.Approval
}

func (s *memApprovals) CreateApproval(_ context.Context, a approval.Approval, maxOpen int) (approval.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, o := range s.list {
		if o.OrgID == a.OrgID && o.CredType == a.CredType && o.CredID == a.CredID && o.Status == approval.Open && o.ExpiresAt.After(time.Now()) {
			n++
		}
	}
	if n >= maxOpen {
		return a, approval.ErrTooMany
	}
	a.Status, a.CreatedAt = approval.Open, time.Now()
	s.list = append(s.list, a)
	return a, nil
}

func (s *memApprovals) Approval(_ context.Context, orgID uint32, id string) (approval.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.list {
		if a.OrgID == orgID && a.ID == id {
			return a, nil
		}
	}
	return approval.Approval{}, approval.ErrNotFound
}

func (s *memApprovals) ListApprovals(_ context.Context, orgID uint32, open bool, limit int) ([]approval.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []approval.Approval
	for _, a := range slices.Backward(s.list) {
		if a.OrgID == orgID && (!open || a.Status == approval.Open) && len(out) < limit {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *memApprovals) update(orgID uint32, id string, f func(*approval.Approval) error) (approval.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.list {
		if s.list[i].OrgID == orgID && s.list[i].ID == id {
			err := f(&s.list[i])
			return s.list[i], err
		}
	}
	return approval.Approval{}, approval.ErrNotFound
}

func (s *memApprovals) DecideApproval(_ context.Context, orgID uint32, id, status string, by int64) (approval.Approval, error) {
	return s.update(orgID, id, func(a *approval.Approval) error {
		if a.Status != approval.Open || !a.ExpiresAt.After(time.Now()) {
			return approval.ErrDecided
		}
		now := time.Now()
		a.Status, a.DecidedBy, a.DecidedAt = status, by, &now
		return nil
	})
}

func (s *memApprovals) FinishApproval(_ context.Context, orgID uint32, id, status string, result json.RawMessage, errText string) error {
	_, err := s.update(orgID, id, func(a *approval.Approval) error {
		a.Status, a.Result, a.Error = status, result, errText
		return nil
	})
	return err
}

func (s *memApprovals) ExpireApprovals(_ context.Context, orgID uint32) ([]approval.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []approval.Approval
	for i, a := range s.list {
		if a.OrgID == orgID && a.Status == approval.Open && !a.ExpiresAt.After(time.Now()) {
			s.list[i].Status = approval.Expired
			out = append(out, s.list[i])
		}
	}
	return out, nil
}

type memGoals struct {
	mu   sync.Mutex
	list []sites.Goal
}

func (s *memGoals) ListGoalsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Goal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []sites.Goal
	for _, g := range s.list {
		if g.OrgID == orgID && g.SiteID == siteID {
			out = append(out, g)
		}
	}
	return out, nil
}

func (s *memGoals) GetGoal(_ context.Context, orgID, siteID uint32, id int64) (sites.Goal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.list {
		if g.OrgID == orgID && g.SiteID == siteID && g.ID == id {
			return g, nil
		}
	}
	return sites.Goal{}, sites.ErrGoalNotFound
}

func (s *memGoals) CreateGoal(_ context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g.ID, g.OrgID = int64(len(s.list)+1), orgID
	s.list = append(s.list, g)
	return g, nil
}

func (s *memGoals) UpdateGoal(_ context.Context, orgID uint32, g sites.Goal) (sites.Goal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.list {
		if s.list[i].OrgID == orgID && s.list[i].ID == g.ID {
			s.list[i] = g
			return g, nil
		}
	}
	return g, sites.ErrGoalNotFound
}

func (s *memGoals) DeleteGoal(_ context.Context, orgID, siteID uint32, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(g sites.Goal) bool { return g.OrgID == orgID && g.SiteID == siteID && g.ID == id })
	return nil
}

type memSegments struct {
	mu   sync.Mutex
	list []sites.Segment
}

func (s *memSegments) ListSegments(_ context.Context, orgID, _ uint32, _ sites.Owner) ([]sites.Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.list), nil
}

func (s *memSegments) GetSegment(_ context.Context, _ uint32, id int64) (sites.Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, g := range s.list {
		if g.ID == id {
			return g, nil
		}
	}
	return sites.Segment{}, sites.ErrSegmentNotFound
}

func (s *memSegments) CreateSegment(_ context.Context, g sites.Segment) (sites.Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g.ID = int64(len(s.list) + 1)
	s.list = append(s.list, g)
	return g, nil
}

func (s *memSegments) UpdateSegment(_ context.Context, g sites.Segment) (sites.Segment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.list {
		if s.list[i].ID == g.ID {
			s.list[i] = g
		}
	}
	return g, nil
}

func (s *memSegments) DeleteSegment(_ context.Context, _ uint32, id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = slices.DeleteFunc(s.list, func(g sites.Segment) bool { return g.ID == id })
	return nil
}

// memSiteWriter adds sites to a fakeSites.
type memSiteWriter struct {
	mu    sync.Mutex
	sites fakeSites
	next  uint32
	trash []sites.Site
}

func (s *memSiteWriter) AddSite(_ context.Context, orgID uint32, n sites.Site) (sites.Site, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	n.ID, n.OrgID = 100+s.next, orgID
	if n.Kind == "" {
		n.Kind = sites.KindWebsite
	}
	s.sites[orgID] = append(s.sites[orgID], n)
	return n, nil
}

func (*memSiteWriter) UpdateSite(_ context.Context, _ uint32, n sites.Site) (sites.Site, error) {
	return n, nil
}
func (*memSiteWriter) DeleteSite(context.Context, uint32, uint32) error { return nil }

// TrashSite takes the site out of the fakeSites (every lookup misses it) into trash.
func (s *memSiteWriter) TrashSite(_ context.Context, orgID, siteID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.sites[orgID], func(x sites.Site) bool { return x.ID == siteID })
	if i < 0 {
		return sites.ErrSiteNotFound
	}
	s.trash = append(s.trash, s.sites[orgID][i])
	s.sites[orgID] = slices.Delete(s.sites[orgID], i, i+1)
	return nil
}

func (s *memSiteWriter) RestoreSite(_ context.Context, orgID, siteID uint32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.trash, func(x sites.Site) bool { return x.ID == siteID && x.OrgID == orgID })
	if i < 0 {
		return sites.ErrSiteNotFound
	}
	s.sites[orgID] = append(s.sites[orgID], s.trash[i])
	s.trash = slices.Delete(s.trash, i, i+1)
	return nil
}

func (s *memSiteWriter) TrashedSites(context.Context, uint32) ([]sites.TrashedSite, error) {
	return nil, nil
}

// reportStore serves annotations from a fakeExplore and saved reports from a memConfig; the other methods are not
// used by the write tools.
type reportStore struct {
	api.ReportStore
	ex  *fakeExplore
	cfg *memConfig
}

func (r reportStore) ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error) {
	return r.cfg.ListCustomReports(ctx, orgID, siteID, o)
}

func (r reportStore) GetCustomReport(ctx context.Context, orgID uint32, id int64) (sites.CustomReport, error) {
	return r.cfg.GetCustomReport(ctx, orgID, id)
}

func (r reportStore) CreateCustomReport(ctx context.Context, c sites.CustomReport) (sites.CustomReport, error) {
	return r.cfg.CreateCustomReport(ctx, c)
}

func (r reportStore) UpdateCustomReport(ctx context.Context, c sites.CustomReport) (sites.CustomReport, error) {
	return r.cfg.UpdateCustomReport(ctx, c)
}

func (r reportStore) DeleteCustomReport(ctx context.Context, orgID uint32, id int64) error {
	return r.cfg.DeleteCustomReport(ctx, orgID, id)
}

func (r reportStore) GroupsByIDs(context.Context, []uint32) (map[uint32][]uint32, error) {
	return nil, nil
}

func (r reportStore) CreateAnnotation(ctx context.Context, a sites.Annotation) (sites.Annotation, error) {
	return r.ex.CreateAnnotation(ctx, a)
}

// writeDeps are the stores behind the internal API of a test server.
type writeDeps struct {
	writes    *memWrites
	approvals *memApprovals
	goals     *memGoals
	segments  *memSegments
	siteW     *memSiteWriter
	cfg       *memConfig
	api       http.Handler
}

// withWrites gives o the write machinery: an internal API over in-memory stores (o.Sites must be a fakeSites, o.Explore
// a *fakeExplore or nil) and in-memory write references and approvals.
func withWrites(o Options) (Options, *writeDeps) {
	fs := o.Sites.(fakeSites)
	ex, _ := o.Explore.(*fakeExplore)
	if ex == nil {
		ex = &fakeExplore{}
	}
	d := &writeDeps{writes: &memWrites{}, approvals: &memApprovals{}, goals: &memGoals{}, segments: &memSegments{},
		siteW: &memSiteWriter{sites: fs}, cfg: &memConfig{}}
	mux := http.NewServeMux()
	api.Register(mux, api.Options{Sites: fs, Audit: o.Audit, BaseURL: "https://adnek.test", Catalog: semantic.DefaultCatalog(),
		CustomReports: reportStore{ex: ex, cfg: d.cfg},
		Goals:         d.goals, Segments: d.segments, SiteWriter: d.siteW,
		Dashboards: d.cfg, Funnels: d.cfg, CalcMetrics: d.cfg, Tracking: d.cfg, SiteKeys: d.cfg, Privacy: d.cfg, AuditLog: d.cfg,
		Exception: o.Exception, ErrorStates: o.ErrorStates})
	d.api = mux
	o.API, o.Writes, o.Approvals, o.Goals, o.Segments = mux, d.writes, d.approvals, d.goals, d.segments
	if o.Dashboards == nil {
		o.Dashboards = d.cfg
	}
	if o.Funnels == nil {
		o.Funnels = d.cfg
	}
	if o.CalcMetrics == nil {
		o.CalcMetrics = d.cfg
	}
	if o.Dimensions == nil {
		o.Dimensions = d.cfg
	}
	if o.State == nil {
		o.State = d.cfg
	}
	if o.Explore == nil {
		o.Explore = cfgExplore{fakeExplore: ex, cfg: d.cfg}
	}
	if o.BaseURL == "" {
		o.BaseURL = "https://adnek.test"
	}
	return o, d
}
