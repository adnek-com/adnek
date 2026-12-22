package api

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// tableEngine answers every query with a page table (a formula-looking label included).
type tableEngine struct{ got semantic.Query }

func (e *tableEngine) Run(_ context.Context, _ semantic.Scope, q semantic.Query) (*semantic.Result, error) {
	e.got = q
	return &semantic.Result{
		Columns: []semantic.Column{{ID: "page", Kind: "dimension", Type: "string"}, {ID: "visitors", Kind: "metric", Type: "number"},
			{ID: "bounce_rate", Kind: "metric", Type: "number"}},
		Rows: [][]any{{"/pricing", uint64(1200), 41.25}, {"=HYPERLINK(\"x\")", uint64(3), 0.0}},
	}, nil
}

func TestExportQuery(t *testing.T) {
	eng := &tableEngine{}
	api := newTestAPIWith(t, Options{Engine: eng})
	body := map[string]any{"site_ids": []uint32{1}, "from": "2026-11-01", "to": "2026-11-30", "metrics": []string{"visitors", "bounce_rate"},
		"dimensions": []string{"page"}, "limit": 50}

	resp := api.Post("/api/v1/query/export?format=csv&name=example.com%20pages", bearer("org1"), body)
	if resp.Code != http.StatusOK || eng.got.Limit != exportMaxRows {
		t.Fatalf("csv = %d (limit %d) %s", resp.Code, eng.got.Limit, resp.Body)
	}
	if ct, cd := resp.Header().Get("Content-Type"), resp.Header().Get("Content-Disposition"); !strings.HasPrefix(ct, "text/csv") ||
		cd != `attachment; filename="example.com-pages.csv"` {
		t.Fatalf("headers %q %q", ct, cd)
	}
	want := "Page,Visitors,Bounce rate (%)\n/pricing,1200,41.25\n\"'=HYPERLINK(\"\"x\"\")\",3,0\n"
	if got := resp.Body.String(); got != want {
		t.Fatalf("csv:\n%s\nwant:\n%s", got, want)
	}

	resp = api.Post("/api/v1/query/export?format=tsv", bearer("org1"), body)
	if !strings.HasPrefix(resp.Body.String(), "Page\tVisitors\tBounce rate (%)\n/pricing\t1200\t41.25\n") ||
		resp.Header().Get("Content-Disposition") != `attachment; filename="adnek-2026-11-01-2026-11-30.tsv"` {
		t.Fatalf("tsv: %q %q", resp.Body.String(), resp.Header().Get("Content-Disposition"))
	}

	resp = api.Post("/api/v1/query/export?format=xlsx", bearer("org1"), body)
	z, err := zip.NewReader(bytes.NewReader(resp.Body.Bytes()), int64(resp.Body.Len()))
	if err != nil {
		t.Fatalf("xlsx: %v", err)
	}
	var sheet string
	for _, f := range z.File {
		if f.Name == "xl/worksheets/sheet1.xml" {
			r, _ := f.Open()
			b, _ := io.ReadAll(r)
			sheet = string(b)
		}
	}
	for _, want := range []string{`<c r="B2" s="2"><v>1200</v></c>`, `<c r="C2" s="3"><v>41.25</v></c>`, `>Bounce rate (%)<`} {
		if !strings.Contains(sheet, want) {
			t.Fatalf("sheet lacks %s: %s", want, sheet)
		}
	}

	for name, tc := range map[string]struct {
		path, tok string
		want      int
	}{
		"other org's site": {"/api/v1/query/export", "org1", http.StatusNotFound},
		"unknown format":   {"/api/v1/query/export?format=pdf", "org1", http.StatusUnprocessableEntity},
		"no stats:read":    {"/api/v1/query/export", "ingest", http.StatusForbidden},
	} {
		b := body
		if name == "other org's site" {
			b = merge(body, "site_ids", []uint32{2})
		}
		if resp := api.Post(tc.path, bearer(tc.tok), b); resp.Code != tc.want {
			t.Errorf("%s = %d, want %d", name, resp.Code, tc.want)
		}
	}
}

// fakeEventStore is an in-memory notify.EventStore.
type fakeEventStore struct {
	ws   []notify.EventWebhook
	next int64
}

func (f *fakeEventStore) ListEventWebhooks(_ context.Context, orgID, siteID uint32) ([]notify.EventWebhook, error) {
	var out []notify.EventWebhook
	for _, w := range f.ws {
		if w.OrgID == orgID && w.SiteID == siteID {
			out = append(out, w)
		}
	}
	return out, nil
}

func (f *fakeEventStore) GetEventWebhook(_ context.Context, orgID uint32, id int64) (notify.EventWebhook, error) {
	for _, w := range f.ws {
		if w.OrgID == orgID && w.ID == id {
			return w, nil
		}
	}
	return notify.EventWebhook{}, notify.ErrNotFound
}

func (f *fakeEventStore) CreateEventWebhook(_ context.Context, w notify.EventWebhook) (notify.EventWebhook, error) {
	for _, x := range f.ws {
		if x.SiteID == w.SiteID && x.ChannelID == w.ChannelID {
			return w, notify.ErrExists
		}
	}
	f.next++
	w.ID = f.next
	f.ws = append(f.ws, w)
	return w, nil
}

func (f *fakeEventStore) UpdateEventWebhook(_ context.Context, w notify.EventWebhook) (notify.EventWebhook, error) {
	for i, x := range f.ws {
		if x.OrgID == w.OrgID && x.ID == w.ID {
			f.ws[i] = w
			return w, nil
		}
	}
	return w, notify.ErrNotFound
}

func (f *fakeEventStore) DeleteEventWebhook(_ context.Context, orgID uint32, id int64) error {
	for i, x := range f.ws {
		if x.OrgID == orgID && x.ID == id {
			f.ws = append(f.ws[:i], f.ws[i+1:]...)
			return nil
		}
	}
	return notify.ErrNotFound
}

func (f *fakeEventStore) ActiveEventWebhooks(context.Context) ([]notify.EventWebhook, error) {
	return f.ws, nil
}
func (f *fakeEventStore) InsertEventDeliveries(context.Context, []notify.Delivery) error { return nil }
func (f *fakeEventStore) EventDeliveryCounts(context.Context, []int64) (map[int64]int, error) {
	return nil, nil
}
func (f *fakeEventStore) RecordDroppedEvents(context.Context, notify.Delivery) error { return nil }
func (f *fakeEventStore) QueuedEventKeys(context.Context, uint32, []int64, []string) (map[notify.EventKey]bool, error) {
	return nil, nil
}

// TestEventWebhooks: alerts:write creates and edits, viewers read, the channel must be the org's, one webhook per
// site and channel, other orgs and unreadable sites are 404.
func TestEventWebhooks(t *testing.T) {
	store := &fakeNotify{}
	events := &fakeEventStore{}
	sealer, _ := iam.NewSealer(make([]byte, 32))
	svc := &notify.Service{Store: store, Events: events, Sites: testSites, Catalog: semantic.DefaultCatalog(), Sealer: sealer}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test", Notify: svc}))
	ch, _, err := svc.NewChannel(context.Background(), 1, "CRM", notify.KindWebhook, "https://hooks.example/a", "", 1)
	if err != nil {
		t.Fatal(err)
	}
	other, _, _ := svc.NewChannel(context.Background(), 2, "Theirs", notify.KindWebhook, "https://hooks.example/b", "", 3)
	body := map[string]any{"channel_id": ch.ID, "events": []string{"order", "goal"}}
	for _, tc := range []struct {
		name string
		tok  string
		body map[string]any
		want int
	}{
		{"viewer", "vic", body, http.StatusForbidden},
		{"other org", "eve", body, http.StatusNotFound},
		{"foreign channel", "ana", merge(body, "channel_id", other.ID), http.StatusUnprocessableEntity},
		{"bad event", "ana", merge(body, "events", []string{"pageview"}), http.StatusUnprocessableEntity},
		{"goals no goal", "ana", merge(merge(body, "events", []string{"order"}), "goal_ids", []int64{5}), http.StatusUnprocessableEntity},
		{"analyst", "ana", body, http.StatusCreated},
		{"same channel", "ana", body, http.StatusConflict},
	} {
		if resp := api.Post("/api/v1/sites/1/webhooks", bearer(tc.tok), tc.body); resp.Code != tc.want {
			t.Errorf("%s: create = %d %s, want %d", tc.name, resp.Code, resp.Body, tc.want)
		}
	}
	if len(events.ws) != 1 || strings.Join(events.ws[0].Events, ",") != "goal,order" || !events.ws[0].Enabled {
		t.Fatalf("stored %+v", events.ws)
	}
	id := events.ws[0].ID
	var list EventWebhooksOutput
	resp := api.Get("/api/v1/sites/1/webhooks", bearer("vic"))
	_ = json.Unmarshal(resp.Body.Bytes(), &list.Body)
	if resp.Code != http.StatusOK || len(list.Body.Webhooks) != 1 || list.Body.Webhooks[0].Editable {
		t.Fatalf("viewer list = %d %s", resp.Code, resp.Body)
	}
	path := fmt.Sprintf("/api/v1/sites/1/webhooks/%d", id)
	if resp := api.Patch(path, bearer("ana"), map[string]any{"enabled": false}); resp.Code != http.StatusOK || events.ws[0].Enabled {
		t.Fatalf("pause = %d %s", resp.Code, resp.Body)
	}
	if resp := api.Patch(fmt.Sprintf("/api/v1/sites/3/webhooks/%d", id), bearer("ana"), map[string]any{"enabled": true}); resp.Code != http.StatusNotFound {
		t.Fatalf("patch via another site = %d", resp.Code)
	}
	if resp := api.Get(fmt.Sprintf("/api/v1/orgs/1/deliveries?webhook_id=%d", id), bearer("sam")); resp.Code != http.StatusNotFound {
		t.Fatalf("sam reads the log of site 1 = %d", resp.Code)
	}
	if resp := api.Get(fmt.Sprintf("/api/v1/orgs/1/deliveries?webhook_id=%d", id), bearer("vic")); resp.Code != http.StatusOK {
		t.Fatalf("viewer reads the log = %d %s", resp.Code, resp.Body)
	}
	if resp := api.Delete(path, bearer("vic")); resp.Code != http.StatusForbidden {
		t.Fatalf("viewer delete = %d", resp.Code)
	}
	if resp := api.Delete(path, bearer("ana")); resp.Code != http.StatusNoContent || len(events.ws) != 0 {
		t.Fatalf("delete = %d", resp.Code)
	}

	// A group has no events of its own (they carry the member's site id): a webhook on it would never fire.
	gs := fakeSites{1: append(slices.Clone(testSites[1]), sites.Site{ID: 5, OrgID: 1, Name: "Shops", Kind: sites.KindGroup, Timezone: "UTC"})}
	api = humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: gs, Auth: segmentUsers(), Version: "test", Notify: svc}))
	if resp := api.Post("/api/v1/sites/5/webhooks", bearer("ana"), body); resp.Code != http.StatusUnprocessableEntity || !strings.Contains(resp.Body.String(), "no events of its own") || len(events.ws) != 0 {
		t.Fatalf("webhook on a group = %d %s", resp.Code, resp.Body)
	}
}

func TestSitePDFEndpoint(t *testing.T) {
	svc := &notify.Service{Runner: &tableEngine{}, Catalog: semantic.DefaultCatalog(), Sites: testSites}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test", Notify: svc}))
	body := map[string]any{"title": "Pages · a.example", "from": "2026-11-01", "to": "2026-11-30",
		"blocks": []map[string]any{{"kind": "top", "metrics": []string{"visitors"}, "dimension": "page"}}}
	resp := api.Post("/api/v1/sites/1/report.pdf", bearer("vic"), body)
	if resp.Code != http.StatusOK || !bytes.HasPrefix(resp.Body.Bytes(), []byte("%PDF-")) ||
		resp.Header().Get("Content-Disposition") != `attachment; filename="Pages-a.example.pdf"` {
		t.Fatalf("pdf = %d %q %.40s", resp.Code, resp.Header().Get("Content-Disposition"), resp.Body)
	}
	if resp := api.Post("/api/v1/sites/1/report.pdf", bearer("eve"), body); resp.Code != http.StatusNotFound {
		t.Fatalf("other org = %d", resp.Code)
	}
	if resp := api.Post("/api/v1/sites/1/report.pdf", bearer("vic"), merge(body, "to", "2026-10-01")); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("reversed range = %d", resp.Code)
	}
}

// groupStore knows group 5 with the members 1 and 3; the rest of the report store is unused.
type groupStore struct{ ReportStore }

func (groupStore) GroupsByIDs(_ context.Context, ids []uint32) (map[uint32][]uint32, error) {
	if slices.Contains(ids, 5) {
		return map[uint32][]uint32{5: {1, 3}}, nil
	}
	return nil, nil
}

// A group's PDF shows its members' numbers: like querying the group, it needs stats:read on every member.
func TestGroupPDFNeedsMembers(t *testing.T) {
	ss := fakeSites{1: append(slices.Clone(testSites[1]), sites.Site{ID: 5, OrgID: 1, Name: "Shops", Kind: sites.KindGroup, Timezone: "UTC"})}
	svc := &notify.Service{Runner: &tableEngine{}, Catalog: semantic.DefaultCatalog(), Sites: ss, Groups: groupStore{}}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: ss, Auth: segmentUsers(), Version: "test", Notify: svc,
		CustomReports: groupStore{}}))
	body := map[string]any{"title": "Shops", "from": "2026-11-01", "to": "2026-11-30",
		"blocks": []map[string]any{{"kind": "top", "metrics": []string{"visitors"}, "dimension": "page"}}}
	if resp := api.Post("/api/v1/sites/5/report.pdf", bearer("vic"), body); resp.Code != http.StatusOK {
		t.Errorf("viewer of every member = %d %.200s", resp.Code, resp.Body)
	}
	// sam reads site 3 and the group, not site 1.
	sam := auth.New(principalsFunc(func(tok string) (authz.Principal, bool) {
		return authz.Principal{Kind: authz.KindUser, UserID: 4, OrgID: 1, AAL: 2, AuthTime: time.Now(),
			Cred: authz.Credential{Type: authz.CredPersonalToken, ID: 4}, Grants: authz.Grants{
				Orgs:  map[uint32]authz.Membership{1: {Role: authz.RoleMember}},
				Sites: map[uint32]authz.SiteGrant{3: {OrgID: 1, Role: authz.SiteRoleViewer}, 5: {OrgID: 1, Role: authz.SiteRoleViewer}}}}, tok == "sam"
	}), nil)
	api = humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: ss, Auth: sam, Version: "test", Notify: svc, CustomReports: groupStore{}}))
	if resp := api.Post("/api/v1/sites/5/report.pdf", bearer("sam"), body); resp.Code != http.StatusForbidden {
		t.Errorf("member 1 unreadable = %d %.200s", resp.Code, resp.Body)
	}
}
