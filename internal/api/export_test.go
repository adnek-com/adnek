package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/export"
	"github.com/adnek-com/adnek/internal/semantic"
)

type fakeRaw struct{ q semantic.RawEventsQuery }

func (f *fakeRaw) events(_ context.Context, _, siteID uint32, q semantic.RawEventsQuery) (*semantic.RawEventPage, error) {
	f.q = q
	if q.Cursor == "bad" {
		return nil, semantic.ErrInvalidQuery
	}
	vid := "00000000000000aa"
	return &semantic.RawEventPage{NextCursor: "1.x", Events: []semantic.RawEvent{
		{ID: "e1", SiteID: siteID, VisitorID: &vid, Props: map[string]string{}},
		{ID: "e2", SiteID: siteID, Props: map[string]string{}},
	}}, nil
}

// listRawEvents: visits:read gate like the visits log, groups refused, JSON and NDJSON, every page audited.
func TestRawEvents(t *testing.T) {
	vsites := fakeSites{
		1: {{ID: 1, OrgID: 1, Timezone: "Europe/Berlin", VisitorLogEnabled: true, Kind: "website"},
			{ID: 3, OrgID: 1, Timezone: "UTC", Kind: "app"},
			{ID: 4, OrgID: 1, Timezone: "UTC", Kind: "group", VisitorLogEnabled: true}},
		2: {{ID: 2, OrgID: 2, Timezone: "UTC", VisitorLogEnabled: true}},
	}
	user := func(role authz.OrgRole, vd bool, scopes ...authz.Permission) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: scopes},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: role, VisitorData: vd}}}}
	}
	tokens := map[string]authz.Principal{
		"admin":   user(authz.RoleAdmin, false, authz.VisitsRead),
		"analyst": user(authz.RoleAnalyst, false, authz.VisitsRead),
		"stats":   user(authz.RoleAdmin, false, authz.StatsRead),
	}
	log := &auditLog{}
	raw := &fakeRaw{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: vsites, Version: "test", RawEvents: raw.events, Audit: &audit.Writer{Store: log},
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
	}))
	for name, tc := range map[string]struct {
		tok, url string
		want     int
	}{
		"admin":         {"admin", "/api/v1/sites/1/events?from=2026-03-01&to=2026-03-02", http.StatusOK},
		"no add-on":     {"analyst", "/api/v1/sites/1/events", http.StatusForbidden},
		"stats scope":   {"stats", "/api/v1/sites/1/events", http.StatusForbidden},
		"log off":       {"admin", "/api/v1/sites/3/events", http.StatusForbidden},
		"group":         {"admin", "/api/v1/sites/4/events", http.StatusBadRequest},
		"foreign site":  {"admin", "/api/v1/sites/2/events", http.StatusNotFound},
		"bad cursor":    {"admin", "/api/v1/sites/1/events?cursor=bad", http.StatusUnprocessableEntity},
		"limit too big": {"admin", "/api/v1/sites/1/events?limit=10001", http.StatusUnprocessableEntity},
	} {
		if r := api.Get(tc.url, bearer(tc.tok)); r.Code != tc.want {
			t.Errorf("%s: status = %d, want %d: %s", name, r.Code, tc.want, r.Body)
		}
	}

	log.evs = nil
	r := api.Get("/api/v1/sites/1/events?from=2026-03-01&to=2026-03-02&limit=2", bearer("admin"))
	var page semantic.RawEventPage
	if err := json.Unmarshal(r.Body.Bytes(), &page); err != nil || len(page.Events) != 2 || page.NextCursor != "1.x" ||
		r.Header().Get("X-adnek-Next-Cursor") != "1.x" || !strings.HasPrefix(r.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("json page = %d %v %s", r.Code, err, r.Body)
	}
	if raw.q.From != "2026-03-01" || raw.q.Timezone != "Europe/Berlin" || raw.q.Limit != 2 || !raw.q.VisitorIDs {
		t.Errorf("engine got %+v, want the range in the site's zone with visitor ids (visits:read on the site)", raw.q)
	}
	r = api.Get("/api/v1/sites/1/events?format=ndjson&cursor=1.y", bearer("admin"))
	lines := strings.Split(strings.TrimSpace(r.Body.String()), "\n")
	if r.Header().Get("Content-Type") != "application/x-ndjson" || len(lines) != 2 || !strings.Contains(lines[0], `"visitor_id":"00000000000000aa"`) ||
		!strings.Contains(lines[1], `"visitor_id":null`) || raw.q.Cursor != "1.y" {
		t.Errorf("ndjson = %s %s", r.Header().Get("Content-Type"), r.Body)
	}
	if got := strings.Join(log.actions(), " "); got != "visits.read:raw_events visits.read:raw_events" || log.evs[1].Details["page"] != "next" {
		t.Errorf("audit = %q %v", got, log.evs)
	}
}

type fakeExport struct {
	d    *export.Destination
	runs []export.Run
	in   export.Input
}

func (f *fakeExport) Get(context.Context, uint32) (export.Destination, []export.Run, error) {
	if f.d == nil {
		return export.Destination{}, nil, export.ErrNotConfigured
	}
	return *f.d, f.runs, nil
}

func (f *fakeExport) Save(_ context.Context, orgID uint32, in export.Input) (export.Destination, error) {
	f.in = in
	if in.Bucket == "Bad" {
		return export.Destination{}, &export.InvalidError{Msg: "bucket must be a valid bucket name"}
	}
	f.d = &export.Destination{OrgID: orgID, Enabled: in.Enabled, Endpoint: in.Endpoint, Bucket: in.Bucket, AccessKeyID: in.AccessKeyID,
		SecretSealed: []byte("s"), VisitorIDs: in.VisitorIDs}
	return *f.d, nil
}

func (f *fakeExport) Delete(context.Context, uint32) error {
	if f.d == nil {
		return export.ErrNotConfigured
	}
	f.d = nil
	return nil
}

// The data export settings: org:manage only, the secret never returned, the status per site from the runs, audited.
func TestDataExportSettings(t *testing.T) {
	member := func(role authz.OrgRole) authz.Principal {
		return authz.Principal{Kind: authz.KindUser, UserID: 1, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred:   authz.Credential{Type: authz.CredPersonalToken, ID: 9, Scopes: []authz.Permission{authz.OrgManage, authz.OrgRead}},
			Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: role}}}}
	}
	session := member(authz.RoleAdmin) // changes are sensitive: a browser session with a fresh sign-in
	session.OrgID, session.Cred = 0, authz.Credential{Type: authz.CredSession}
	tokens := map[string]authz.Principal{"admin": member(authz.RoleAdmin), "analyst": member(authz.RoleAnalyst), "session": session}
	log := &auditLog{}
	fe := &fakeExport{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{
		Sites: fakeSites{}, Version: "test", Export: fe, Audit: &audit.Writer{Store: log},
		Auth: auth.New(principalsFunc(func(tok string) (authz.Principal, bool) { p, ok := tokens[tok]; return p, ok }), nil),
	}))
	path := "/api/v1/orgs/1/data-export"
	if r := api.Get(path, bearer("admin")); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"destination":null`) {
		t.Fatalf("not set up = %d %s", r.Code, r.Body)
	}
	if r := api.Get(path, bearer("analyst")); r.Code != http.StatusForbidden {
		t.Errorf("analyst = %d", r.Code)
	}
	if r := api.Get("/api/v1/orgs/2/data-export", bearer("admin")); r.Code != http.StatusNotFound {
		t.Errorf("other org = %d", r.Code)
	}
	log.evs = nil // the denials above are audited too
	body := map[string]any{"enabled": true, "endpoint": "https://s3.example.com", "bucket": "bkt", "access_key_id": "AK",
		"secret_access_key": "top-secret", "visitor_ids": true}
	if r := api.Put(path, bearer("admin"), body); r.Code != http.StatusForbidden || !strings.Contains(r.Body.String(), "session_required") {
		t.Errorf("token save = %d %s", r.Code, r.Body)
	}
	log.evs = nil
	r := api.Put(path, bearer("session"), body)
	if r.Code != http.StatusOK || strings.Contains(r.Body.String(), "top-secret") || !strings.Contains(r.Body.String(), `"secret_set":true`) ||
		fe.in.Secret != "top-secret" || !fe.in.VisitorIDs {
		t.Fatalf("save = %d %s, input %+v", r.Code, r.Body, fe.in)
	}
	body["bucket"] = "Bad"
	if r := api.Put(path, bearer("session"), body); r.Code != http.StatusUnprocessableEntity || !strings.Contains(r.Body.String(), "bucket") {
		t.Errorf("invalid = %d %s", r.Code, r.Body)
	}
	day := func(s string) time.Time { d, _ := time.Parse(time.DateOnly, s); return d }
	at := time.Date(2026, 12, 13, 3, 0, 0, 0, time.UTC)
	fe.runs = []export.Run{ // newest day first
		{SiteID: 5, Day: day("2026-12-12"), OK: false, Attempts: 3, Error: "bucket answered 403", FinishedAt: at},
		{SiteID: 7, Day: day("2026-12-12"), OK: true, Events: 10, Visits: 2, FinishedAt: at},
		{SiteID: 5, Day: day("2026-12-11"), OK: true, Events: 4, Visits: 1, FinishedAt: at.Add(-24 * time.Hour)},
	}
	var got DataExportSettings
	_ = json.Unmarshal(api.Get(path, bearer("admin")).Body.Bytes(), &got)
	if len(got.Sites) != 2 {
		t.Fatalf("sites = %+v", got.Sites)
	}
	if s := got.Sites[0]; s.SiteID != 5 || *s.LastDay != "2026-12-11" || s.Events != 4 || s.OK || s.FailedTimes != 3 || s.Error == "" {
		t.Errorf("failing site = %+v", s)
	}
	if s := got.Sites[1]; s.SiteID != 7 || *s.LastDay != "2026-12-12" || !s.OK || s.Error != "" {
		t.Errorf("ok site = %+v", s)
	}
	if r := api.Delete(path, bearer("session")); r.Code != http.StatusNoContent {
		t.Errorf("delete = %d", r.Code)
	}
	if r := api.Delete(path, bearer("session")); r.Code != http.StatusNotFound {
		t.Errorf("delete again = %d", r.Code)
	}
	if got := strings.Join(log.actions(), " "); got != "data_export.saved:data_export data_export.deleted:data_export" {
		t.Errorf("audit = %q", got)
	}
	if strings.Contains(strings.Join(func() []string {
		var s []string
		for _, e := range log.evs {
			b, _ := json.Marshal(e.Details)
			s = append(s, string(b))
		}
		return s
	}(), ""), "top-secret") {
		t.Error("the secret reached the audit log")
	}
}
