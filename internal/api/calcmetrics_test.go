package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// fakeCalcs is an in-memory CalcStore.
type fakeCalcs struct {
	list []sites.CalculatedMetric
	next int64
}

func (f *fakeCalcs) ListCalculatedMetrics(_ context.Context, orgID uint32) ([]sites.CalculatedMetric, error) {
	var out []sites.CalculatedMetric
	for _, m := range f.list {
		if m.OrgID == orgID {
			out = append(out, m)
		}
	}
	return out, nil
}

func (f *fakeCalcs) GetCalculatedMetric(_ context.Context, orgID uint32, id int64) (sites.CalculatedMetric, error) {
	i := slices.IndexFunc(f.list, func(m sites.CalculatedMetric) bool { return m.OrgID == orgID && m.ID == id })
	if i < 0 {
		return sites.CalculatedMetric{}, sites.ErrCalcNotFound
	}
	return f.list[i], nil
}

func (f *fakeCalcs) CreateCalculatedMetric(_ context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	if err := m.Validate(); err != nil {
		return m, err
	}
	f.next++
	m.ID = f.next
	f.list = append(f.list, m)
	return m, nil
}

func (f *fakeCalcs) UpdateCalculatedMetric(ctx context.Context, m sites.CalculatedMetric) (sites.CalculatedMetric, error) {
	if _, err := f.GetCalculatedMetric(ctx, m.OrgID, m.ID); err != nil {
		return m, err
	}
	for i := range f.list {
		if f.list[i].ID == m.ID {
			f.list[i] = m
		}
	}
	return m, nil
}

func (f *fakeCalcs) DeleteCalculatedMetric(_ context.Context, orgID uint32, id int64) error {
	n := len(f.list)
	f.list = slices.DeleteFunc(f.list, func(m sites.CalculatedMetric) bool { return m.OrgID == orgID && m.ID == id })
	if len(f.list) == n {
		return sites.ErrCalcNotFound
	}
	return nil
}

func TestCalculatedMetricsAPI(t *testing.T) {
	store := &fakeCalcs{list: []sites.CalculatedMetric{{ID: 50, OrgID: 2, Name: "Foreign", Op: "ratio", MetricA: "visits", MetricB: "visitors", Format: "number"}}, next: 50}
	var changed []uint32
	o := Options{CalcMetrics: store, CalcChanged: func(org uint32) { changed = append(changed, org) }}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))

	body := map[string]any{"name": "Pages per visitor", "op": "ratio", "metric_a": "pageviews", "metric_b": "visitors", "format": "number"}
	if resp := api.Post("/api/v1/orgs/1/calculated-metrics", bearer("org1"), body); resp.Code != http.StatusForbidden {
		t.Fatalf("read token create: %d", resp.Code)
	}
	resp := api.Post("/api/v1/orgs/1/calculated-metrics", bearer("writer"), body)
	if resp.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	var m CalcMetric
	if err := json.Unmarshal(resp.Body.Bytes(), &m); err != nil || m.Metric != "calc:51" || m.Name != "Pages per visitor" {
		t.Fatalf("created = %s", resp.Body)
	}
	for name, b := range map[string]map[string]any{
		"unknown metric": {"name": "x", "op": "ratio", "metric_a": "nope", "metric_b": "visits", "format": "number"},
		"nested":         {"name": "x", "op": "ratio", "metric_a": "calc:51", "metric_b": "visits", "format": "number"},
		"bad op":         {"name": "x", "op": "product", "metric_a": "visits", "metric_b": "visits", "format": "number"},
	} {
		if resp := api.Post("/api/v1/orgs/1/calculated-metrics", bearer("writer"), b); resp.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, resp.Code, resp.Body)
		}
	}
	if resp := api.Patch("/api/v1/orgs/1/calculated-metrics/51", bearer("writer"), map[string]any{"format": "percent", "metric_a": "goal:3:conversions"}); resp.Code != http.StatusOK ||
		!strings.Contains(resp.Body.String(), `"format":"percent"`) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
	resp = api.Get("/api/v1/orgs/1/calculated-metrics", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"metric":"calc:51"`) || strings.Contains(resp.Body.String(), "Foreign") {
		t.Fatalf("list: %d %s", resp.Code, resp.Body)
	}
	resp = api.Get("/api/v1/catalog?org_id=1", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `"calculated":[{"id":"calc:51"`) {
		t.Fatalf("catalog: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Get("/api/v1/catalog?org_id=2", bearer("org1")); resp.Code == http.StatusOK {
		t.Fatalf("catalog of a foreign org: %d", resp.Code)
	}
	if resp := api.Patch("/api/v1/orgs/2/calculated-metrics/50", bearer("writer"), map[string]any{"name": "x"}); resp.Code != http.StatusNotFound && resp.Code != http.StatusForbidden {
		t.Fatalf("foreign patch: %d", resp.Code)
	}
	if resp := api.Delete("/api/v1/orgs/1/calculated-metrics/51", bearer("writer")); resp.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", resp.Code, resp.Body)
	}
	if !slices.Equal(changed, []uint32{1, 1, 1}) {
		t.Errorf("CalcChanged = %v, want one per write", changed)
	}
}

func TestEventPropsAPI(t *testing.T) {
	var gotScope semantic.Scope
	var gotEvent string
	o := Options{PropKeys: func(_ context.Context, s semantic.Scope, siteID uint32, event string) ([]semantic.PropKey, error) {
		gotScope, gotEvent = s, event
		return []semantic.PropKey{{Key: "plan", Events: 3}}, nil
	}}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))
	resp := api.Get("/api/v1/sites/1/event-props?event=signup", bearer("org1"))
	if resp.Code != http.StatusOK || !strings.Contains(resp.Body.String(), `{"key":"plan","events":3}`) {
		t.Fatalf("props: %d %s", resp.Code, resp.Body)
	}
	if gotEvent != "signup" || gotScope.OrgID != 1 || !slices.Equal(gotScope.SiteIDs, []uint32{1}) {
		t.Fatalf("scope %+v event %q", gotScope, gotEvent)
	}
	if resp := api.Get("/api/v1/sites/2/event-props", bearer("org1")); resp.Code != http.StatusNotFound {
		t.Fatalf("foreign site: %d", resp.Code)
	}
}

func TestGoalConditionsAPI(t *testing.T) {
	store := &fakeGoals{}
	o := Options{Goals: store}
	o.Sites, o.Auth, o.Version = testSites, auth.New(testVerifier{}, nil), "test"
	api := humatest.Wrap(t, Register(http.NewServeMux(), o))
	resp := api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": "Pro", "match_type": "event_name", "match_value": "sub",
		"value_mode": "event", "conditions": []map[string]string{{"key": "plan", "op": "eq", "value": "pro"}}})
	if resp.Code != http.StatusCreated || !strings.Contains(resp.Body.String(), `"conditions":[{"key":"plan","op":"eq","value":"pro"}]`) ||
		!strings.Contains(resp.Body.String(), `"value_mode":"event"`) {
		t.Fatalf("create: %d %s", resp.Code, resp.Body)
	}
	if resp := api.Post("/api/v1/sites/1/goals", bearer("writer"), map[string]any{"name": "Bad", "match_type": "event_name", "match_value": "sub",
		"conditions": []map[string]string{{"key": "a'] OR 1=1 --", "op": "eq", "value": "x"}}}); resp.Code != http.StatusUnprocessableEntity {
		t.Fatalf("injection key: %d", resp.Code)
	}
	// Changing the type away from event_name drops the event-only settings.
	resp = api.Patch("/api/v1/sites/1/goals/1", bearer("writer"), map[string]any{"match_type": "path_matches", "match_value": "/blog/*"})
	if resp.Code != http.StatusOK || strings.Contains(resp.Body.String(), "conditions") || !strings.Contains(resp.Body.String(), `"value_mode":"fixed"`) {
		t.Fatalf("patch: %d %s", resp.Code, resp.Body)
	}
}
