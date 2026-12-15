package api

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type fakeGDPR struct{ visits int }

func (f fakeGDPR) FindSubject(_ context.Context, _, _ uint32, q semantic.SubjectQuery) (*semantic.Subject, error) {
	if q.By == "bad" {
		return nil, semantic.ErrInvalidQuery
	}
	s := &semantic.Subject{Visits: []semantic.Visit{}, VisitCount: f.visits, EventCount: 2, Truncated: f.visits > semantic.SubjectMaxVisits}
	for i := range f.visits {
		s.SessionIDs, s.VisitorIDs = append(s.SessionIDs, uint64(i+1)), append(s.VisitorIDs, 7)
	}
	return s, nil
}

func (fakeGDPR) SubjectEvents(context.Context, uint32, uint32, []uint64, []uuid.UUID) ([]semantic.SubjectEvent, []semantic.SubjectItem, error) {
	return []semantic.SubjectEvent{{VisitID: "v1", Type: "event", Name: "=HYPERLINK()", Value: -5, Props: map[string]string{"a": "b"}}},
		[]semantic.SubjectItem{{VisitID: "v1", SKU: "s"}}, nil
}

type fakeDeleter struct{ calls *int }

func (d fakeDeleter) DeleteVisits(context.Context, uint32, uint32, []uint64, []uuid.UUID, []uint64) error {
	*d.calls++
	return nil
}

func TestGDPR(t *testing.T) {
	deletes := 0
	o := Options{GDPR: fakeGDPR{visits: 1}, VisitDeleter: fakeDeleter{&deletes}}
	o.Sites, o.Version = testSites, "test"
	o.Auth = auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		switch tok {
		case "gdpr":
			return svcToken(1, authz.PrivacyGDPR), true
		case "stats":
			return svcToken(1, authz.StatsRead, authz.VisitsRead, authz.SitesManage), true
		}
		return authz.Principal{}, false
	}), nil)
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))
	q := map[string]any{"by": "visitor_id", "value": "00000000000000c8"}

	if r := api.Post("/api/v1/sites/1/gdpr/search", bearer("gdpr"), q); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"visit_count":1`) ||
		strings.Contains(r.Body.String(), "session") {
		t.Fatalf("search: %d %s", r.Code, r.Body)
	}
	r := api.Post("/api/v1/sites/1/gdpr/export", bearer("gdpr"), map[string]any{"by": "visitor_id", "value": "x", "format": "csv"})
	rows, err := csv.NewReader(r.Body).ReadAll()
	if r.Code != http.StatusOK || err != nil || len(rows) != 2 || rows[1][6] != "'=HYPERLINK()" || rows[1][7] != "-5" ||
		!strings.Contains(r.Header().Get("Content-Disposition"), ".csv") {
		t.Fatalf("csv export: %d %v %v", r.Code, err, rows)
	}
	r = api.Post("/api/v1/sites/1/gdpr/export", bearer("gdpr"), q)
	var exp SubjectExport
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &exp) != nil || len(exp.Events) != 1 || len(exp.Items) != 1 || exp.SiteDomain != "a.example" {
		t.Fatalf("json export: %d %s", r.Code, r.Body)
	}

	for name, tc := range map[string]struct {
		tok, path string
		body      any
		want      int
	}{
		"visits:read is not enough":       {"stats", "search", q, http.StatusForbidden},
		"foreign site":                    {"gdpr", "../2/gdpr/search", q, http.StatusNotFound},
		"bad identifier":                  {"gdpr", "search", map[string]any{"by": "bad", "value": "x"}, http.StatusUnprocessableEntity},
		"delete is session only":          {"gdpr", "delete", map[string]any{"by": "visitor_id", "value": "x", "expected_visits": 1}, http.StatusForbidden},
		"delete needs typed confirmation": {"gdpr", "delete", map[string]any{"by": "visitor_id", "value": "x"}, http.StatusUnprocessableEntity},
	} {
		path := "/api/v1/sites/1/gdpr/" + tc.path
		if strings.HasPrefix(tc.path, "../") {
			path = "/api/v1/sites/" + strings.TrimPrefix(tc.path, "../")
		}
		if got := api.Post(path, bearer(tc.tok), tc.body).Code; got != tc.want {
			t.Errorf("%s: %d, want %d", name, got, tc.want)
		}
	}
	if deletes != 0 {
		t.Fatal("a refused request deleted data")
	}

	// Deletion is sensitive: a session owner passes only within the step-up window.
	h := &handlers{o: o}
	for age, want := range map[time.Duration]bool{time.Minute: true, time.Hour: false} {
		p := authz.Principal{Kind: authz.KindUser, UserID: 1, AAL: 2, AuthTime: time.Now().Add(-age), Cred: authz.Credential{Type: authz.CredSession, ID: 9},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleOwner}}}}
		if _, _, err := h.site(authz.WithPrincipal(context.Background(), p), authz.PrivacyGDPR, 1, authz.Sensitive); (err == nil) != want {
			t.Errorf("signed in %v ago: err = %v", age, err)
		}
	}
}

// ResourceOrg resolves sites, the trashed ones included, as the Postgres function does.
func (f *memSites) ResourceOrg(_ context.Context, kind string, id int64) (uint32, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.m[uint32(id)]; ok && kind == "site" {
		return s.OrgID, nil
	}
	if s, ok := f.trash[uint32(id)]; ok && kind == "site" {
		return s.OrgID, nil
	}
	return 0, nil
}

// TestGDPRTrashedSite: the GDPR tools reach a site in the trash (IT-1), so an erasure during its 30 days there is
// complete and restoring it cannot bring the data back; a trashed site of another org stays unknown.
func TestGDPRTrashedSite(t *testing.T) {
	deletes := 0
	store := newMemSites(sites.Site{ID: 1, OrgID: 1, Name: "A", Domain: "a.example", Kind: sites.KindWebsite},
		sites.Site{ID: 2, OrgID: 2, Name: "B", Domain: "b.example", Kind: sites.KindWebsite})
	for _, s := range []sites.Site{{ID: 1, OrgID: 1}, {ID: 2, OrgID: 2}} {
		if err := store.TrashSite(context.Background(), s.OrgID, s.ID); err != nil {
			t.Fatal(err)
		}
	}
	o := Options{GDPR: fakeGDPR{visits: 1}, VisitDeleter: fakeDeleter{&deletes}, Sites: store, SiteWriter: store, ResourceOrgs: store, Version: "test"}
	o.Auth = auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		switch tok {
		case "gdpr":
			return svcToken(1, authz.PrivacyGDPR), true
		case "stats":
			return svcToken(1, authz.StatsRead, authz.SitesManage), true
		}
		return authz.Principal{}, false
	}), nil)
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))
	q := map[string]any{"by": "visitor_id", "value": "00000000000000c8"}
	if r := api.Post("/api/v1/sites/1/gdpr/search", bearer("gdpr"), q); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"visit_count":1`) {
		t.Fatalf("search in the trash: %d %s", r.Code, r.Body)
	}
	r := api.Post("/api/v1/sites/1/gdpr/export", bearer("gdpr"), q)
	var exp SubjectExport
	if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &exp) != nil || exp.SiteID != 1 || exp.SiteDomain != "a.example" {
		t.Fatalf("export in the trash: %d %s", r.Code, r.Body)
	}
	if r := api.Post("/api/v1/sites/1/gdpr/search", bearer("stats"), q); r.Code != http.StatusForbidden {
		t.Errorf("without privacy:gdpr: %d", r.Code)
	}
	if r := api.Post("/api/v1/sites/2/gdpr/search", bearer("gdpr"), q); r.Code != http.StatusNotFound {
		t.Errorf("trashed site of another org: %d", r.Code)
	}
	// Deleting (a session with a fresh sign-in) reaches it too.
	h := &handlers{o: o}
	p := authz.Principal{Kind: authz.KindUser, UserID: 1, AAL: 2, AuthTime: time.Now(), Cred: authz.Credential{Type: authz.CredSession, ID: 9},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleOwner}}}}
	if s, err := h.siteOrTrashed(authz.WithPrincipal(context.Background(), p), authz.PrivacyGDPR, 1, authz.Sensitive); err != nil || s.OrgID != 1 || s.Domain != "a.example" {
		t.Errorf("delete in the trash: %+v %v", s, err)
	}
}

func TestCompliancePresets(t *testing.T) {
	store := fakePrivacy{}
	o := Options{Privacy: store}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	if r := api.Get("/api/v1/privacy/presets", bearer("org1")); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"id":"cnil"`) {
		t.Fatalf("presets: %d %s", r.Code, r.Body)
	}
	var got Privacy
	patch := func(body map[string]any) {
		t.Helper()
		r := api.Patch("/api/v1/sites/1/privacy", bearer("writer"), body)
		if r.Code != http.StatusOK || json.Unmarshal(r.Body.Bytes(), &got) != nil {
			t.Fatalf("patch %v: %d %s", body, r.Code, r.Body)
		}
	}
	patch(map[string]any{"preset": "strict_eu"})
	if got.Preset != "strict_eu" || got.RetentionMonths != 6 || got.LocationDetail != "country" {
		t.Fatalf("strict_eu: %+v", got)
	}
	patch(map[string]any{"location_detail": "city"})
	if got.Preset != "custom" {
		t.Fatalf("manual change: preset %q", got.Preset)
	}
	patch(map[string]any{"preset": "cnil"})
	if got.Preset != "cnil" || got.ConsentMode != "cookieless" {
		t.Fatalf("cnil: %+v", got)
	}
	if r := api.Patch("/api/v1/sites/1/privacy", bearer("writer"), map[string]any{"preset": "lax"}); r.Code != http.StatusUnprocessableEntity {
		t.Errorf("unknown preset: %d", r.Code)
	}
}
