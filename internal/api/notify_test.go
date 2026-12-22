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

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/notify"
	"github.com/adnek-com/adnek/internal/semantic"
)

// fakeNotify is an in-memory notify.Store with the store's org scoping (only what the handlers call).
type fakeNotify struct {
	notify.Store
	alerts   []notify.Alert
	reports  []notify.Report
	channels []notify.Channel
	next     int64
}

func (f *fakeNotify) id() int64 { f.next++; return f.next }

func (f *fakeNotify) ListAlerts(_ context.Context, orgID, siteID uint32) ([]notify.Alert, error) {
	var out []notify.Alert
	for _, a := range f.alerts {
		if a.OrgID == orgID && a.SiteID == siteID {
			out = append(out, a)
		}
	}
	return out, nil
}

func (f *fakeNotify) GetAlert(_ context.Context, orgID uint32, id int64) (notify.Alert, error) {
	if i := slices.IndexFunc(f.alerts, func(a notify.Alert) bool { return a.OrgID == orgID && a.ID == id }); i >= 0 {
		return f.alerts[i], nil
	}
	return notify.Alert{}, notify.ErrNotFound
}

func (f *fakeNotify) CreateAlert(_ context.Context, a notify.Alert) (notify.Alert, error) {
	a.ID = f.id()
	f.alerts = append(f.alerts, a)
	return a, nil
}

func (f *fakeNotify) UpdateAlert(_ context.Context, a notify.Alert) (notify.Alert, error) {
	i := slices.IndexFunc(f.alerts, func(x notify.Alert) bool { return x.OrgID == a.OrgID && x.ID == a.ID })
	if i < 0 {
		return a, notify.ErrNotFound
	}
	f.alerts[i] = a
	return a, nil
}

func (f *fakeNotify) DeleteAlert(_ context.Context, orgID uint32, id int64) error {
	n := len(f.alerts)
	f.alerts = slices.DeleteFunc(f.alerts, func(a notify.Alert) bool { return a.OrgID == orgID && a.ID == id })
	if len(f.alerts) == n {
		return notify.ErrNotFound
	}
	return nil
}

func (f *fakeNotify) ListReports(_ context.Context, orgID uint32) ([]notify.Report, error) {
	var out []notify.Report
	for _, r := range f.reports {
		if r.OrgID == orgID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeNotify) GetReport(_ context.Context, orgID uint32, id int64) (notify.Report, error) {
	if i := slices.IndexFunc(f.reports, func(r notify.Report) bool { return r.OrgID == orgID && r.ID == id }); i >= 0 {
		return f.reports[i], nil
	}
	return notify.Report{}, notify.ErrNotFound
}

func (f *fakeNotify) CreateReport(_ context.Context, r notify.Report) (notify.Report, error) {
	r.ID = f.id()
	f.reports = append(f.reports, r)
	return r, nil
}

func (f *fakeNotify) UpdateReport(_ context.Context, r notify.Report) (notify.Report, error) {
	i := slices.IndexFunc(f.reports, func(x notify.Report) bool { return x.OrgID == r.OrgID && x.ID == r.ID })
	if i < 0 {
		return r, notify.ErrNotFound
	}
	f.reports[i] = r
	return r, nil
}

func (f *fakeNotify) ListChannels(_ context.Context, orgID uint32) ([]notify.Channel, error) {
	var out []notify.Channel
	for _, c := range f.channels {
		if c.OrgID == orgID {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f *fakeNotify) GetChannel(_ context.Context, orgID uint32, id int64) (notify.Channel, error) {
	if i := slices.IndexFunc(f.channels, func(c notify.Channel) bool { return c.OrgID == orgID && c.ID == id }); i >= 0 {
		return f.channels[i], nil
	}
	return notify.Channel{}, notify.ErrNotFound
}

func (f *fakeNotify) CreateChannel(_ context.Context, c notify.Channel) (notify.Channel, error) {
	c.ID = f.id()
	f.channels = append(f.channels, c)
	return c, nil
}

func (f *fakeNotify) ChannelUsage(context.Context, uint32) (map[int64]int, error) { return nil, nil }

func (f *fakeNotify) ListDeliveries(context.Context, notify.DeliveryFilter) ([]notify.Delivery, error) {
	return []notify.Delivery{{Kind: notify.KindEmail, Target: "alice@example.com"}, {Kind: notify.KindSlack, Target: "#ops"}}, nil
}

// TestNotifyPermissions: alerts:write (analyst) writes, viewers read, other orgs and unreadable sites are 404,
// site-restricted credentials cannot touch org-wide channels, reports need alerts:write on every site.
func TestNotifyPermissions(t *testing.T) {
	store := &fakeNotify{}
	sealer, _ := iam.NewSealer(make([]byte, 32))
	cat := semantic.DefaultCatalog()
	svc := &notify.Service{Store: store, Sites: testSites, Catalog: cat, Sealer: sealer}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test",
		Catalog: cat, Notify: svc}))
	alert := map[string]any{"name": "Low traffic", "metric": "visits", "filter": "", "period": "day", "condition": "below",
		"threshold": 100, "channels": map[string]any{"member_ids": []int64{1}, "channel_ids": []int64{}}}
	for name, tc := range map[string]struct {
		tok  string
		site uint32
		body map[string]any
		want int
	}{
		"analyst":             {"ana", 1, alert, http.StatusCreated},
		"viewer":              {"vic", 1, alert, http.StatusForbidden},
		"other org":           {"eve", 1, alert, http.StatusNotFound},
		"no targets":          {"ana", 1, merge(alert, "channels", map[string]any{"member_ids": []int64{}, "channel_ids": []int64{}}), http.StatusUnprocessableEntity},
		"unknown metric":      {"ana", 1, merge(alert, "metric", "nope"), http.StatusUnprocessableEntity},
		"visitor filter":      {"ana", 1, merge(alert, "filter", "visitor_id==1"), http.StatusUnprocessableEntity},
		"foreign channel":     {"ana", 1, merge(alert, "channels", map[string]any{"member_ids": []int64{}, "channel_ids": []int64{999}}), http.StatusUnprocessableEntity},
		"site outside grant":  {"sam", 1, alert, http.StatusNotFound},
		"restricted token ok": {"ana1", 1, alert, http.StatusCreated},
	} {
		if resp := api.Post(fmt.Sprintf("/api/v1/sites/%d/alerts", tc.site), bearer(tc.tok), tc.body); resp.Code != tc.want {
			t.Errorf("%s: create alert = %d %s, want %d", name, resp.Code, resp.Body, tc.want)
		}
	}
	id := store.alerts[0].ID
	if resp := api.Get("/api/v1/sites/1/alerts", bearer("vic")); resp.Code != http.StatusOK || !json.Valid(resp.Body.Bytes()) {
		t.Errorf("viewer list = %d", resp.Code)
	}
	if resp := api.Patch(fmt.Sprintf("/api/v1/sites/3/alerts/%d", id), bearer("ana"), map[string]any{"enabled": false}); resp.Code != http.StatusNotFound {
		t.Errorf("alert via another site = %d", resp.Code)
	}
	store.alerts[0].State = notify.StateFiring
	resp := api.Patch(fmt.Sprintf("/api/v1/sites/1/alerts/%d", id), bearer("ana"), map[string]any{"threshold": 50})
	var a AlertView
	_ = json.Unmarshal(resp.Body.Bytes(), &a)
	if resp.Code != http.StatusOK || a.Threshold != 50 || a.State != notify.StateOK {
		t.Errorf("rule change = %d %+v (resets the state)", resp.Code, a)
	}
	if resp := api.Delete(fmt.Sprintf("/api/v1/sites/1/alerts/%d", id), bearer("eve")); resp.Code != http.StatusNotFound {
		t.Errorf("delete by other org = %d", resp.Code)
	}

	ch := map[string]any{"name": "#ops", "kind": "webhook", "url": "https://hooks.example/x"}
	if resp := api.Post("/api/v1/orgs/1/notification-channels", bearer("ana1"), ch); resp.Code != http.StatusForbidden {
		t.Errorf("site-restricted token creates a channel = %d", resp.Code)
	}
	if resp := api.Post("/api/v1/orgs/1/notification-channels", bearer("ana"), merge(ch, "url", "http://hooks.example/x")); resp.Code != http.StatusUnprocessableEntity {
		t.Errorf("http channel = %d", resp.Code)
	}
	resp = api.Post("/api/v1/orgs/1/notification-channels", bearer("ana"), ch)
	var created struct {
		Channel ChannelView
		Secret  string
	}
	_ = json.Unmarshal(resp.Body.Bytes(), &created)
	if resp.Code != http.StatusCreated || created.Secret == "" || created.Channel.Host != "hooks.example" {
		t.Errorf("create channel = %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/orgs/1/notification-channels", bearer("vic")); resp.Code != http.StatusOK ||
		strings.Contains(resp.Body.String(), "hooks.example/x") || strings.Contains(resp.Body.String(), "whsec_") {
		t.Errorf("list channels = %d %s (never the URL or secret)", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/orgs/1/notification-channels", bearer("eve")); resp.Code != http.StatusNotFound {
		t.Errorf("other org lists channels = %d", resp.Code)
	}

	report := map[string]any{"name": "Weekly", "site_ids": []uint32{1, 3}, "period": "weekly", "send_hour": 8,
		"timezone": "Europe/Berlin", "csv": false, "member_ids": []int64{1}, "enabled": true,
		"sections": []map[string]any{{"kind": "kpis", "metrics": []string{"visitors"}}}}
	for name, tc := range map[string]struct {
		tok  string
		org  uint32
		body map[string]any
		want int
	}{
		"analyst":           {"ana", 1, report, http.StatusCreated},
		"viewer":            {"vic", 1, report, http.StatusForbidden},
		"other org's site":  {"ana", 1, merge(report, "site_ids", []uint32{1, 2}), http.StatusNotFound},
		"other org":         {"eve", 1, report, http.StatusNotFound},
		"restricted token":  {"ana1", 1, report, http.StatusNotFound},
		"visitor-level top": {"ana", 1, merge(report, "sections", []map[string]any{{"kind": "top", "dimension": "visitor_id", "metrics": []string{"visits"}}}), http.StatusUnprocessableEntity},
	} {
		if resp := api.Post(fmt.Sprintf("/api/v1/orgs/%d/reports", tc.org), bearer(tc.tok), tc.body); resp.Code != tc.want {
			t.Errorf("%s: create report = %d %s, want %d", name, resp.Code, resp.Body, tc.want)
		}
	}
	// sam reads site 3 only: the report over sites 1 and 3 is invisible to him.
	var list struct{ Reports []ReportView }
	resp = api.Get("/api/v1/orgs/1/reports", bearer("sam"))
	_ = json.Unmarshal(resp.Body.Bytes(), &list)
	if resp.Code != http.StatusOK || len(list.Reports) != 0 {
		t.Errorf("sam lists %d reports (%d)", len(list.Reports), resp.Code)
	}
	resp = api.Get("/api/v1/orgs/1/reports", bearer("vic"))
	_ = json.Unmarshal(resp.Body.Bytes(), &list)
	if len(list.Reports) != 1 || list.Reports[0].Editable {
		t.Errorf("viewer lists %+v", list.Reports)
	}
	rid := store.reports[0].ID
	if resp := api.Get(fmt.Sprintf("/api/v1/orgs/1/deliveries?report_id=%d", rid), bearer("sam")); resp.Code != http.StatusNotFound {
		t.Errorf("sam reads the report's log = %d", resp.Code)
	}
	if resp := api.Get("/api/v1/orgs/1/deliveries", bearer("vic")); resp.Code != http.StatusForbidden {
		t.Errorf("viewer reads the org-wide log = %d", resp.Code)
	}
	resp = api.Get(fmt.Sprintf("/api/v1/orgs/1/deliveries?alert_id=%d", id), bearer("vic"))
	if body := resp.Body.String(); resp.Code != http.StatusOK || strings.Contains(body, "alice@") || !strings.Contains(body, "a***@example.com") || !strings.Contains(body, "#ops") {
		t.Errorf("viewer reads an alert's log (recipients masked) = %d %s", resp.Code, body)
	}
	if resp := api.Get(fmt.Sprintf("/api/v1/orgs/1/deliveries?alert_id=%d", id), bearer("ana")); !strings.Contains(resp.Body.String(), "a***@example.com") {
		t.Errorf("analyst (no members:read) reads an alert's log unmasked = %d %s", resp.Code, resp.Body)
	}
}

func merge(m map[string]any, k string, v any) map[string]any {
	out := map[string]any{}
	for key, val := range m {
		out[key] = val
	}
	out[k] = v
	return out
}

// Delivery logs show recipients' addresses only to callers who may read members (members:read).
func TestDeliveriesMaskEmails(t *testing.T) {
	as := func(role authz.OrgRole) context.Context {
		return authz.WithPrincipal(t.Context(), authz.Principal{Kind: authz.KindUser, UserID: 1, AAL: 2, AuthTime: time.Now(),
			Cred: authz.Credential{Type: authz.CredSession}, Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: role}}}})
	}
	ds := func() []notify.Delivery {
		return []notify.Delivery{{Kind: "email", Target: "alice@example.com", Error: "550 <alice@example.com>: unknown"}, {Kind: "slack", Target: "#ops"}}
	}
	got := deliveriesOutput(as(authz.RoleViewer), 1, ds()).Body.Deliveries
	if got[0].Target != "a***@example.com" || strings.Contains(got[0].Error, "alice") || got[1].Target != "#ops" {
		t.Errorf("viewer sees %+v", got)
	}
	if got := deliveriesOutput(as(authz.RoleOwner), 1, ds()).Body.Deliveries; got[0].Target != "alice@example.com" {
		t.Errorf("owner sees %+v", got)
	}
}

// memberList is the iam.Store of TestRecipientsMaskEmails: one active member of org 1.
type memberList struct{ iam.Store }

func (memberList) ListMembers(context.Context, uint32) ([]iam.Member, error) {
	return []iam.Member{{User: iam.User{ID: 7, Email: "alice@example.com", Name: "Alice", Status: "active"}, Role: authz.RoleViewer}}, nil
}

// API-4: the org-wide recipient list needs alerts:write, which analysts hold; their addresses need members:read.
func TestRecipientsMaskEmails(t *testing.T) {
	svc, err := iam.New(memberList{}, iam.Config{})
	if err != nil {
		t.Fatal(err)
	}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test", IAM: svc}))
	resp := api.Get("/api/v1/orgs/1/notification-recipients", bearer("ana"))
	if body := resp.Body.String(); resp.Code != http.StatusOK || strings.Contains(body, "alice@") || !strings.Contains(body, "a***@example.com") || !strings.Contains(body, "Alice") {
		t.Errorf("analyst lists recipients = %d %s, want masked addresses with names", resp.Code, body)
	}
}
