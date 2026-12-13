package api

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
)

type fakeVisits struct{ q semantic.VisitsQuery }

func (f *fakeVisits) Visits(_ context.Context, _, _ uint32, q semantic.VisitsQuery) (*semantic.VisitList, error) {
	f.q = q
	return &semantic.VisitList{Visits: []semantic.Visit{{ID: "k1", VisitorID: "p1", Goals: []semantic.VisitGoal{}}}}, nil
}

func (f *fakeVisits) Visit(_ context.Context, _, _ uint32, key string) (*semantic.VisitDetail, uint64, error) {
	if key != "k1" {
		return nil, 0, semantic.ErrVisitNotFound
	}
	return &semantic.VisitDetail{Visit: semantic.Visit{ID: "k1", Goals: []semantic.VisitGoal{}}, ActionList: []semantic.VisitAction{}}, 0xabc, nil
}

func (f *fakeVisits) Visitor(_ context.Context, _, _ uint32, key string) (*semantic.VisitorProfile, uint64, error) {
	if key != "p1" {
		return nil, 0, semantic.ErrVisitNotFound
	}
	return &semantic.VisitorProfile{VisitorID: "p1", ProfileSummary: semantic.ProfileSummary{VisitCount: 1}}, 0xabc, nil
}

const testUserID = "ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12ab12"

func (f *fakeVisits) User(_ context.Context, _, _ uint32, id string) (*semantic.UserProfile, error) {
	if id != testUserID {
		return nil, semantic.ErrVisitNotFound
	}
	return &semantic.UserProfile{UserID: id, Visitors: 2, ProfileSummary: semantic.ProfileSummary{VisitCount: 3}}, nil
}

type auditLog struct {
	mu  sync.Mutex
	evs []audit.Event
}

func (a *auditLog) InsertAuditEvent(_ context.Context, e audit.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.evs = append(a.evs, e)
	return nil
}

func (a *auditLog) actions() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, e := range a.evs {
		out = append(out, e.Action+":"+e.TargetType)
	}
	return out
}

// TestVisitsAccess: visits:read gate, audit with pseudonymised visitor ids only.
func TestVisitsAccess(t *testing.T) {
	vsites := fakeSites{
		1: {{ID: 1, OrgID: 1, Name: "On", Timezone: "Europe/Berlin", VisitorLogEnabled: true},
			{ID: 3, OrgID: 1, Name: "Off", Timezone: "UTC"}},
		2: {{ID: 2, OrgID: 2, Name: "Other", Timezone: "UTC", VisitorLogEnabled: true}},
	}
	user := func(id int64, role authz.OrgRole, vd bool, scopes ...authz.Permission) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: id, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: scopes},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: role, VisitorData: vd}}}}
	}
	tokens := map[string]authz.Principal{
		"admin":   user(1, authz.RoleAdmin, false, authz.VisitsRead),
		"analyst": user(2, authz.RoleAnalyst, false, authz.VisitsRead),
		"vd":      user(3, authz.RoleAnalyst, true, authz.VisitsRead),
		"stats":   user(4, authz.RoleAdmin, false, authz.StatsRead),
	}
	log := &auditLog{}
	hasher, _ := audit.NewIDHasher(make([]byte, 32))
	fv := &fakeVisits{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: vsites, Version: "test", Visits: fv, Audit: &audit.Writer{Store: log}, AuditIDs: hasher,
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
	}))
	list := "/api/v1/sites/%s/visits?from=2026-03-01&to=2026-03-31"
	for name, tc := range map[string]struct {
		tok, url string
		want     int
		detail   string
	}{
		"admin list":          {"admin", strings.Replace(list, "%s", "1", 1) + "&filter=country%3D%3DDE", http.StatusOK, ""},
		"admin visit":         {"admin", "/api/v1/sites/1/visits/k1", http.StatusOK, ""},
		"admin profile":       {"admin", "/api/v1/sites/1/visitors/p1", http.StatusOK, ""},
		"unknown visit":       {"admin", "/api/v1/sites/1/visits/zz", http.StatusNotFound, ""},
		"unknown visitor":     {"admin", "/api/v1/sites/1/visitors/zz", http.StatusNotFound, ""},
		"user profile":        {"vd", "/api/v1/sites/1/users/" + testUserID, http.StatusOK, "\"visitors\":2"},
		"unknown user":        {"admin", "/api/v1/sites/1/users/zz", http.StatusNotFound, ""},
		"user no add-on":      {"analyst", "/api/v1/sites/1/users/" + testUserID, http.StatusForbidden, "add-on"},
		"user log off":        {"admin", "/api/v1/sites/3/users/" + testUserID, http.StatusForbidden, "turned off"},
		"user foreign site":   {"admin", "/api/v1/sites/2/users/" + testUserID, http.StatusNotFound, ""},
		"analyst add-on":      {"vd", strings.Replace(list, "%s", "1", 1), http.StatusOK, ""},
		"analyst no add-on":   {"analyst", strings.Replace(list, "%s", "1", 1), http.StatusForbidden, "add-on"},
		"log off":             {"admin", strings.Replace(list, "%s", "3", 1), http.StatusForbidden, "turned off"},
		"log off no add-on":   {"analyst", "/api/v1/sites/3/visitors/p1", http.StatusForbidden, "add-on"},
		"token without scope": {"stats", strings.Replace(list, "%s", "1", 1), http.StatusForbidden, ""},
		"foreign site":        {"admin", strings.Replace(list, "%s", "2", 1), http.StatusNotFound, ""},
		"bad filter":          {"admin", strings.Replace(list, "%s", "1", 1) + "&filter=nope", http.StatusBadRequest, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r := api.Get(tc.url, bearer(tc.tok))
			if r.Code != tc.want || !strings.Contains(r.Body.String(), tc.detail) {
				t.Errorf("status = %d, want %d (%q): %s", r.Code, tc.want, tc.detail, r.Body)
			}
		})
	}
	api.Get(strings.Replace(list, "%s", "1", 1)+"&filter=country%3D%3DDE", bearer("vd"))
	if fv.q.Timezone != "Europe/Berlin" || len(fv.q.Filters) != 1 || fv.q.Filters[0].Dimension != "country" {
		t.Errorf("engine got %+v, want the site's timezone and the parsed filter", fv.q)
	}

	berlin, _ := time.LoadLocation("Europe/Berlin")
	api.Get("/api/v1/sites/1/visits", bearer("vd"))
	if today := time.Now().In(berlin).Format(time.DateOnly); fv.q.From != today || fv.q.To != today {
		t.Errorf("default range = %s..%s, want today in the site's time zone (%s)", fv.q.From, fv.q.To, today)
	}

	// Every read is audited; visitor ids only as HMAC; repeated identical list requests (live polls) once.
	log.mu.Lock()
	log.evs = nil
	log.mu.Unlock()
	for range 3 {
		api.Get(strings.Replace(list, "%s", "1", 1), bearer("admin"))
	}
	api.Get("/api/v1/sites/1/visitors/p1", bearer("admin"))
	api.Get("/api/v1/sites/1/users/"+testUserID, bearer("admin"))
	api.Get(strings.Replace(list, "%s", "1", 1), bearer("analyst"))
	got := strings.Join(log.actions(), " ")
	if got != "visits.read:visits_log visits.read:visitor visits.read:user authz.denied:" {
		t.Errorf("audit = %q", got)
	}
	e := log.evs[1]
	if e.TargetID != hasher.Hash(1, "0000000000000abc") {
		t.Errorf("visitor target = %q, want the HMAC of the visitor id", e.TargetID)
	}
	if u := log.evs[2]; u.TargetID != hasher.Hash(1, testUserID) || u.Details["view"] != "profile" {
		t.Errorf("user target = %+v, want the HMAC of the stored user id", u)
	}
	if log.evs[3].Details["permission"] != "visits:read" || log.evs[3].Outcome != audit.Denied {
		t.Errorf("denial = %+v", log.evs[3])
	}
}

func TestVisitsUnavailable(t *testing.T) {
	s := fakeSites{1: {{ID: 1, OrgID: 1, VisitorLogEnabled: true}}}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: s, Version: "test", Auth: patVerifier()}))
	if r := api.Get("/api/v1/sites/1/visits?from=2026-03-01&to=2026-03-01", bearer("pat")); r.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", r.Code)
	}
}

func TestRecentAudits(t *testing.T) {
	r := &recentAudits{m: map[string]time.Time{}}
	t0 := time.Now()
	if !r.first("a", t0) || r.first("a", t0.Add(time.Minute)) || !r.first("b", t0) || !r.first("a", t0.Add(auditDedupe+time.Second)) {
		t.Error("dedupe window")
	}
}
