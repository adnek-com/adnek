package mcpserver

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/sites"
)

// memConfig keeps the configuration objects of the P2 config and tracking tools in memory, for the internal API of a
// test server (api.Options) and for the tools' own reads (Options); the Postgres stores are tested in
// internal/storage/postgres. Unimplemented methods of the embedded interfaces are never called by the tools.
type memConfig struct {
	api.DashboardStore
	StateStore
	mu         sync.Mutex
	next       int64
	dashboards []sites.Dashboard
	reports    []sites.CustomReport
	funnels    []sites.Funnel
	calcs      []sites.CalculatedMetric
	dims       []sites.CustomDimension
	search     map[uint32][]string
	keys       []sites.Key
	privacy    map[uint32]sites.Privacy
	privErr    error // UpdatePrivacy fails with it
	readErr    error // GetPrivacy fails with it
	members    []iam.Member
	audit      []audit.Record
}

func (m *memConfig) id() int64 { m.next++; return m.next }

// del removes the elements of list that match.
func del[T any](list *[]T, match func(T) bool) { *list = slices.DeleteFunc(*list, match) }

func put[T any](list []T, v T, same func(T) bool) []T {
	if i := slices.IndexFunc(list, same); i >= 0 {
		list[i] = v
	}
	return list
}

// Dashboards.
func (m *memConfig) ListDashboards(_ context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Dashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.Dashboard
	for _, d := range m.dashboards {
		if d.OrgID == orgID && (d.SiteID == nil || *d.SiteID == siteID) && (d.Visibility == sites.SegmentOrg || d.OwnedBy(o)) {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memConfig) GetDashboard(_ context.Context, _ uint32, id int64) (sites.Dashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.dashboards, func(d sites.Dashboard) bool { return d.ID == id }); i >= 0 {
		return m.dashboards[i], nil
	}
	return sites.Dashboard{}, sites.ErrDashboardNotFound
}

func (m *memConfig) CreateDashboard(_ context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.ID, d.CreatedAt = m.id(), time.Now()
	m.dashboards = append(m.dashboards, d)
	return d, nil
}

func (m *memConfig) UpdateDashboard(_ context.Context, d sites.Dashboard) (sites.Dashboard, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dashboards = put(m.dashboards, d, func(x sites.Dashboard) bool { return x.ID == d.ID })
	return d, nil
}

func (m *memConfig) DeleteDashboard(_ context.Context, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	del(&m.dashboards, func(d sites.Dashboard) bool { return d.ID == id })
	return nil
}

// Saved reports.
func (m *memConfig) ListCustomReports(_ context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.CustomReport
	for _, r := range m.reports {
		if r.OrgID == orgID && r.SiteID == siteID && (r.Visibility == sites.SegmentOrg || r.OwnedBy(o)) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memConfig) GetCustomReport(_ context.Context, _ uint32, id int64) (sites.CustomReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.reports, func(r sites.CustomReport) bool { return r.ID == id }); i >= 0 {
		return m.reports[i], nil
	}
	return sites.CustomReport{}, sites.ErrReportNotFound
}

func (m *memConfig) CreateCustomReport(_ context.Context, r sites.CustomReport) (sites.CustomReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r.ID = m.id()
	m.reports = append(m.reports, r)
	return r, nil
}

func (m *memConfig) UpdateCustomReport(_ context.Context, r sites.CustomReport) (sites.CustomReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reports = put(m.reports, r, func(x sites.CustomReport) bool { return x.ID == r.ID })
	return r, nil
}

func (m *memConfig) DeleteCustomReport(_ context.Context, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	del(&m.reports, func(r sites.CustomReport) bool { return r.ID == id })
	return nil
}

// Funnels.
func (m *memConfig) ListFunnelsBySite(_ context.Context, orgID, siteID uint32) ([]sites.Funnel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.Funnel
	for _, f := range m.funnels {
		if f.OrgID == orgID && f.SiteID == siteID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (m *memConfig) GetFunnel(_ context.Context, orgID, siteID uint32, id int64) (sites.Funnel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.funnels, func(f sites.Funnel) bool { return f.OrgID == orgID && f.SiteID == siteID && f.ID == id }); i >= 0 {
		return m.funnels[i], nil
	}
	return sites.Funnel{}, sites.ErrFunnelNotFound
}

func (m *memConfig) CreateFunnel(_ context.Context, f sites.Funnel) (sites.Funnel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f.ID = m.id()
	m.funnels = append(m.funnels, f)
	return f, nil
}

func (m *memConfig) UpdateFunnel(_ context.Context, f sites.Funnel) (sites.Funnel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.funnels = put(m.funnels, f, func(x sites.Funnel) bool { return x.ID == f.ID })
	return f, nil
}

func (m *memConfig) DeleteFunnel(_ context.Context, _, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	del(&m.funnels, func(f sites.Funnel) bool { return f.ID == id })
	return nil
}

// Calculated metrics.
func (m *memConfig) ListCalculatedMetrics(_ context.Context, orgID uint32) ([]sites.CalculatedMetric, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.CalculatedMetric
	for _, c := range m.calcs {
		if c.OrgID == orgID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *memConfig) GetCalculatedMetric(_ context.Context, orgID uint32, id int64) (sites.CalculatedMetric, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.calcs, func(c sites.CalculatedMetric) bool { return c.OrgID == orgID && c.ID == id }); i >= 0 {
		return m.calcs[i], nil
	}
	return sites.CalculatedMetric{}, sites.ErrCalcNotFound
}

func (m *memConfig) CreateCalculatedMetric(_ context.Context, c sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c.ID = m.id()
	m.calcs = append(m.calcs, c)
	return c, nil
}

func (m *memConfig) UpdateCalculatedMetric(_ context.Context, c sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calcs = put(m.calcs, c, func(x sites.CalculatedMetric) bool { return x.ID == c.ID })
	return c, nil
}

func (m *memConfig) DeleteCalculatedMetric(_ context.Context, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	del(&m.calcs, func(c sites.CalculatedMetric) bool { return c.ID == id })
	return nil
}

// Custom dimensions and site search.
func (m *memConfig) ListCustomDimensions(_ context.Context, _, siteID uint32) ([]sites.CustomDimension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.CustomDimension
	for _, d := range m.dims {
		if d.SiteID == siteID {
			out = append(out, d)
		}
	}
	return out, nil
}

func (m *memConfig) GetCustomDimension(_ context.Context, _, siteID uint32, id int64) (sites.CustomDimension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if i := slices.IndexFunc(m.dims, func(d sites.CustomDimension) bool { return d.SiteID == siteID && d.ID == id }); i >= 0 {
		return m.dims[i], nil
	}
	return sites.CustomDimension{}, sites.ErrDimensionNotFound
}

func (m *memConfig) CreateCustomDimension(_ context.Context, _ uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.ID = m.id()
	m.dims = append(m.dims, d)
	return d, nil
}

func (m *memConfig) UpdateCustomDimension(_ context.Context, _ uint32, d sites.CustomDimension) (sites.CustomDimension, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dims = put(m.dims, d, func(x sites.CustomDimension) bool { return x.ID == d.ID })
	return d, nil
}

func (m *memConfig) DeleteCustomDimension(_ context.Context, _, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	del(&m.dims, func(d sites.CustomDimension) bool { return d.ID == id })
	return nil
}

func (m *memConfig) GetSearchParams(_ context.Context, _, siteID uint32) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.search[siteID]; ok {
		return p, nil
	}
	return sites.DefaultSearchParams, nil
}

func (m *memConfig) UpdateSearchParams(_ context.Context, _, siteID uint32, p []string) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.search == nil {
		m.search = map[uint32][]string{}
	}
	m.search[siteID] = p
	return p, nil
}

// Publishable keys and privacy (also StateStore's).
func (m *memConfig) ListSiteKeys(_ context.Context, _, siteID uint32) ([]sites.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []sites.Key
	for _, k := range m.keys {
		if k.SiteID == siteID {
			out = append(out, k)
		}
	}
	return out, nil
}

func (m *memConfig) CreateSiteKey(_ context.Context, k sites.Key) (sites.Key, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k.ID = m.id()
	m.keys = append(m.keys, k)
	return k, nil
}

func (m *memConfig) UpdateSiteKey(_ context.Context, k sites.Key) (sites.Key, error) { return k, nil }

func (m *memConfig) RevokeSiteKey(_ context.Context, _, _ uint32, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for i := range m.keys {
		if m.keys[i].ID == id {
			m.keys[i].RevokedAt = &now
		}
	}
	return nil
}

func (m *memConfig) GetPrivacy(_ context.Context, _, siteID uint32) (sites.Privacy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readErr != nil {
		return sites.Privacy{}, m.readErr
	}
	if p, ok := m.privacy[siteID]; ok {
		return p, nil
	}
	return sites.DefaultPrivacy(), nil
}

func (m *memConfig) UpdatePrivacy(_ context.Context, _, siteID uint32, p sites.Privacy) (sites.Privacy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.privErr != nil {
		return p, m.privErr
	}
	if m.privacy == nil {
		m.privacy = map[uint32]sites.Privacy{}
	}
	m.privacy[siteID] = p
	return p, nil
}

// Members and the audit log.
func (m *memConfig) ListMembers(context.Context, uint32) ([]iam.Member, error) { return m.members, nil }

func (m *memConfig) ListAuditEvents(_ context.Context, f audit.Filter) ([]audit.Record, error) {
	var out []audit.Record
	for _, r := range m.audit {
		if r.OrgID == f.OrgID && (f.ActionPrefix == "" || len(r.Action) >= len(f.ActionPrefix) && r.Action[:len(f.ActionPrefix)] == f.ActionPrefix) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memConfig) AuditOrgs(context.Context) ([]audit.Org, error) { return nil, nil }
func (m *memConfig) VerifyAuditChain(context.Context, uint32) (audit.ChainStatus, error) {
	return audit.ChainStatus{}, nil
}
func (m *memConfig) AuditChainOrgs(context.Context) ([]uint32, error) { return nil, nil }

// cfgExplore is the tools' ExploreStore over memConfig's saved reports.
type cfgExplore struct {
	*fakeExplore
	cfg *memConfig
}

func (e cfgExplore) ListCustomReports(ctx context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.CustomReport, error) {
	return e.cfg.ListCustomReports(ctx, orgID, siteID, o)
}
