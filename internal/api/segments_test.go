package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeSegments is an in-memory SegmentStore with the store's scoping, visibility and uniqueness rules.
type fakeSegments struct {
	list []sites.Segment
	next int64
}

func (f *fakeSegments) ListSegments(_ context.Context, orgID, siteID uint32, o sites.Owner) ([]sites.Segment, error) {
	out := []sites.Segment{}
	for _, s := range f.list {
		if s.OrgID == orgID && (s.SiteID == nil || *s.SiteID == siteID) && (s.Visibility == sites.SegmentOrg || s.OwnedBy(o)) {
			out = append(out, s)
		}
	}
	slices.SortStableFunc(out, func(a, b sites.Segment) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return out, nil
}

func (f *fakeSegments) GetSegment(_ context.Context, _ uint32, id int64) (sites.Segment, error) {
	if i := slices.IndexFunc(f.list, func(s sites.Segment) bool { return s.ID == id }); i >= 0 {
		return f.list[i], nil
	}
	return sites.Segment{}, sites.ErrSegmentNotFound
}

func (f *fakeSegments) CreateSegment(_ context.Context, s sites.Segment) (sites.Segment, error) {
	if err := s.Validate(); err != nil {
		return s, err
	}
	if f.dup(s) {
		return s, sites.ErrSegmentExists
	}
	f.next++
	s.ID = f.next
	f.list = append(f.list, s)
	return s, nil
}

func (f *fakeSegments) UpdateSegment(_ context.Context, s sites.Segment) (sites.Segment, error) {
	if err := s.Validate(); err != nil {
		return s, err
	}
	i := slices.IndexFunc(f.list, func(x sites.Segment) bool { return x.ID == s.ID && x.OrgID == s.OrgID })
	if i < 0 {
		return s, sites.ErrSegmentNotFound
	}
	if f.dup(s) {
		return s, sites.ErrSegmentExists
	}
	f.list[i] = s
	return s, nil
}

func (f *fakeSegments) DeleteSegment(_ context.Context, orgID uint32, id int64) error {
	i := slices.IndexFunc(f.list, func(x sites.Segment) bool { return x.ID == id && x.OrgID == orgID })
	if i < 0 {
		return sites.ErrSegmentNotFound
	}
	f.list = slices.Delete(f.list, i, i+1)
	return nil
}

func (f *fakeSegments) dup(s sites.Segment) bool {
	return slices.ContainsFunc(f.list, func(x sites.Segment) bool {
		return x.ID != s.ID && x.OrgID == s.OrgID && x.Name == s.Name && x.Visibility == s.Visibility &&
			(s.Visibility == sites.SegmentOrg || x.Owner == s.Owner)
	})
}

// segmentUsers: ana (analyst, org 1), vic (viewer, org 1), eve (owner, org 2), sam (member of org 1 with a viewer
// grant on site 3 only), ana1 (ana's token restricted to site 1).
func segmentUsers() *auth.Authenticator {
	user := func(id int64, org uint32, role authz.OrgRole) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: id, OrgID: org, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: id},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{org: {Role: role}}}}
	}
	return auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		switch tok {
		case "ana":
			return user(1, 1, authz.RoleAnalyst), true
		case "vic":
			return user(2, 1, authz.RoleViewer), true
		case "eve":
			return user(3, 2, authz.RoleOwner), true
		case "sam":
			p := user(4, 1, authz.RoleMember)
			p.Grants.Sites = map[uint32]authz.SiteGrant{3: {OrgID: 1, Role: authz.SiteRoleViewer}}
			return p, true
		case "ana1":
			p := user(1, 1, authz.RoleAnalyst)
			p.Cred.SiteIDs = []uint32{1}
			return p, true
		}
		return authz.Principal{}, false
	}), nil)
}

func TestSegments(t *testing.T) {
	store := &fakeSegments{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test", Segments: store}))
	create := func(tok string, body map[string]any) (int, Segment) {
		t.Helper()
		resp := api.Post("/api/v1/segments", bearer(tok), body)
		var s Segment
		_ = json.Unmarshal(resp.Body.Bytes(), &s)
		return resp.Code, s
	}
	seg := func(name, visibility string, extra ...any) map[string]any {
		m := map[string]any{"site_id": 1, "name": name, "filter": "country==DE,country==AT;device_type==mobile", "visibility": visibility}
		for i := 0; i+1 < len(extra); i += 2 {
			m[extra[i].(string)] = extra[i+1]
		}
		return m
	}

	code, mine := create("vic", seg(" Mobile DACH ", "private", "description", "phones"))
	if code != http.StatusCreated || mine.Name != "Mobile DACH" || !mine.Mine || !mine.Editable || mine.SiteID == nil || *mine.SiteID != 1 {
		t.Fatalf("viewer private create = %d %+v", code, mine)
	}
	code, shared := create("ana", seg("Germany", "org", "filter", "country==DE"))
	if code != http.StatusCreated || !shared.Editable {
		t.Fatalf("analyst shared create = %d %+v", code, shared)
	}
	code, all := create("ana", seg("Mobile", "org", "all_sites", true, "filter", "device_type==mobile"))
	if code != http.StatusCreated || all.SiteID != nil {
		t.Fatalf("all-sites create = %d %+v", code, all)
	}

	for name, tc := range map[string]struct {
		tok  string
		body map[string]any
		want int
	}{
		"viewer cannot share":       {"vic", seg("x", "org"), http.StatusForbidden},
		"regex filter":              {"vic", seg("x", "private", "filter", "page=~^/a"), http.StatusUnprocessableEntity},
		"unknown dimension":         {"vic", seg("x", "private", "filter", "nope==1"), http.StatusUnprocessableEntity},
		"mixed OR":                  {"vic", seg("x", "private", "filter", "country==DE,device_type==mobile"), http.StatusUnprocessableEntity},
		"bad visibility":            {"vic", seg("x", "public"), http.StatusUnprocessableEntity},
		"duplicate shared name":     {"ana", seg("Germany", "org"), http.StatusConflict},
		"same name, private ok":     {"ana", seg("Germany", "private"), http.StatusCreated},
		"other org's site":          {"eve", seg("x", "private"), http.StatusNotFound},
		"site outside the grant":    {"sam", seg("x", "private"), http.StatusNotFound},
		"restricted all-sites":      {"ana1", seg("y", "org", "all_sites", true), http.StatusForbidden},
		"restricted site-level ok":  {"ana1", seg("y", "org"), http.StatusCreated},
		"unknown site":              {"ana", seg("x", "private", "site_id", 99), http.StatusNotFound},
		"member with grant, site 3": {"sam", seg("Mine", "private", "site_id", 3), http.StatusCreated},
	} {
		if code, s := create(tc.tok, tc.body); code != tc.want {
			t.Errorf("%s: create = %d %+v, want %d", name, code, s, tc.want)
		}
	}

	list := func(tok string, site uint32) (int, []Segment) {
		resp := api.Get(fmt.Sprintf("/api/v1/segments?site_id=%d", site), bearer(tok))
		var out struct{ Segments []Segment }
		_ = json.Unmarshal(resp.Body.Bytes(), &out)
		return resp.Code, out.Segments
	}
	names := func(l []Segment) string {
		var n []string
		for _, s := range l {
			n = append(n, fmt.Sprintf("%s/%s/mine=%v/edit=%v", s.Name, s.Visibility, s.Mine, s.Editable))
		}
		return strings.Join(n, ",")
	}
	if code, l := list("vic", 1); code != http.StatusOK || names(l) != "Germany/org/mine=false/edit=false,Mobile/org/mine=false/edit=false,Mobile DACH/private/mine=true/edit=true,y/org/mine=false/edit=false" {
		t.Errorf("viewer list = %d %s", code, names(l))
	}
	if _, l := list("ana", 1); strings.Contains(names(l), "Mobile DACH") || !strings.Contains(names(l), "Germany/private/mine=true") {
		t.Errorf("analyst sees another user's private segment or misses own: %s", names(l))
	}
	if _, l := list("ana1", 1); !strings.Contains(names(l), "Mobile/org/mine=true/edit=false") {
		t.Errorf("a site-restricted token must not edit all-sites segments: %s", names(l))
	}
	if code, l := list("sam", 3); code != http.StatusOK || names(l) != "Mine/private/mine=true/edit=true,Mobile/org/mine=false/edit=false" {
		t.Errorf("site-3 grantee list = %d %s", code, names(l))
	}
	if code, _ := list("sam", 1); code != http.StatusNotFound {
		t.Errorf("list of an unreadable site = %d, want 404", code)
	}
	if code, _ := list("eve", 1); code != http.StatusNotFound {
		t.Errorf("list of another org's site = %d, want 404", code)
	}

	path := func(id int64) string { return fmt.Sprintf("/api/v1/segments/%d", id) }
	for _, tc := range []struct {
		name string
		do   func() int
		want int
	}{
		{"another user's private", func() int { return api.Patch(path(mine.ID), bearer("ana"), map[string]any{"name": "x"}).Code }, http.StatusNotFound},
		{"another org", func() int { return api.Patch(path(shared.ID), bearer("eve"), map[string]any{"name": "x"}).Code }, http.StatusNotFound},
		{"another org delete", func() int { return api.Delete(path(all.ID), bearer("eve")).Code }, http.StatusNotFound},
		{"site outside the grant", func() int { return api.Delete(path(shared.ID), bearer("sam")).Code }, http.StatusNotFound},
		{"viewer on shared", func() int { return api.Patch(path(shared.ID), bearer("vic"), map[string]any{"name": "x"}).Code }, http.StatusForbidden},
		{"viewer deletes shared", func() int { return api.Delete(path(shared.ID), bearer("vic")).Code }, http.StatusForbidden},
		{"member deletes all-sites", func() int { return api.Delete(path(all.ID), bearer("sam")).Code }, http.StatusForbidden},
		{"restricted on all-sites", func() int { return api.Patch(path(all.ID), bearer("ana1"), map[string]any{"name": "x"}).Code }, http.StatusForbidden},
		{"viewer shares own", func() int { return api.Patch(path(mine.ID), bearer("vic"), map[string]any{"visibility": "org"}).Code }, http.StatusForbidden},
		{"invalid filter on update", func() int { return api.Patch(path(mine.ID), bearer("vic"), map[string]any{"filter": "country"}).Code }, http.StatusUnprocessableEntity},
		{"unknown segment", func() int { return api.Delete(path(999), bearer("ana")).Code }, http.StatusNotFound},
		{"analyst renames shared", func() int { return api.Patch(path(shared.ID), bearer("ana"), map[string]any{"name": "DE"}).Code }, http.StatusOK},
		{"analyst unshares all-sites", func() int {
			return api.Patch(path(all.ID), bearer("ana"), map[string]any{"visibility": "private"}).Code
		}, http.StatusOK},
		{"viewer edits own private", func() int {
			return api.Patch(path(mine.ID), bearer("vic"), map[string]any{"filter": "country==FR"}).Code
		}, http.StatusOK},
		{"no store", func() int { return newTestAPIWith(t, Options{}).Get("/api/v1/segments?site_id=1", bearer("org1")).Code }, http.StatusServiceUnavailable},
		{"list needs site_id", func() int { return api.Get("/api/v1/segments", bearer("ana")).Code }, http.StatusUnprocessableEntity},
		{"anonymous", func() int { return api.Get("/api/v1/segments?site_id=1").Code }, http.StatusUnauthorized},
		{"all-sites read by grantee", func() int { return api.Delete(path(all.ID), bearer("vic")).Code }, http.StatusNotFound}, // now ana's private
		{"viewer deletes own private", func() int { return api.Delete(path(mine.ID), bearer("vic")).Code }, http.StatusNoContent},
		{"deleted is gone", func() int { return api.Delete(path(mine.ID), bearer("vic")).Code }, http.StatusNotFound},
		{"owner still sees unshared", func() int { return api.Patch(path(all.ID), bearer("ana"), map[string]any{"description": "d"}).Code }, http.StatusOK},
		{"restricted owner, private ok", func() int { return api.Patch(path(all.ID), bearer("ana1"), map[string]any{"description": "e"}).Code }, http.StatusOK},
	} {
		if got := tc.do(); got != tc.want {
			t.Errorf("%s: status = %d, want %d", tc.name, got, tc.want)
		}
	}
}
