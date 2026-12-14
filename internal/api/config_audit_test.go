package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/danielgtaylor/huma/v2/humatest"

	"github.com/adnek-com/adnek/internal/audit"
)

// TestConfigWritesAudited: creating, changing and deleting goals, funnels, segments, calculated metrics and dashboards
// each leaves an audit entry naming the object.
func TestConfigWritesAudited(t *testing.T) {
	log := &auditLog{}
	api := humatest.Wrap(t, Register(http.NewServeMux(), Options{Sites: testSites, Auth: segmentUsers(), Version: "test",
		Goals: &fakeGoals{}, Funnels: &fakeFunnels{}, Segments: &fakeSegments{}, CalcMetrics: &fakeCalcs{},
		Dashboards: &fakeDashboards{}, Audit: &audit.Writer{Store: log}}))
	tok := bearer("ana") // analyst of org 1
	steps := []map[string]any{{"type": "path_equals", "value": "/"}, {"type": "path_equals", "value": "/a"}}
	for _, tc := range []struct {
		target, create string
		body, patch    map[string]any
	}{
		{"goal", "/api/v1/sites/1/goals", map[string]any{"name": "Signup", "match_type": "path_equals", "match_value": "/signup"}, map[string]any{"name": "Sign-up"}},
		{"funnel", "/api/v1/sites/1/funnels", map[string]any{"name": "Path", "steps": steps}, map[string]any{"archived": true}},
		{"segment", "/api/v1/segments", map[string]any{"site_id": 1, "name": "DE", "filter": "country==DE", "visibility": "private"}, map[string]any{"name": "Germany"}},
		{"calculated_metric", "/api/v1/orgs/1/calculated-metrics", map[string]any{"name": "PPV", "op": "ratio", "metric_a": "pageviews", "metric_b": "visitors", "format": "number"}, map[string]any{"format": "percent"}},
		{"dashboard", "/api/v1/dashboards", map[string]any{"site_id": 1, "name": "Mine", "visibility": "private", "widgets": []any{}}, map[string]any{"name": "Ours"}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			log.evs = nil
			resp := api.Post(tc.create, tok, tc.body)
			var created struct{ ID int64 }
			if err := json.Unmarshal(resp.Body.Bytes(), &created); resp.Code != http.StatusCreated || err != nil {
				t.Fatalf("create = %d: %s", resp.Code, resp.Body)
			}
			path := fmt.Sprintf("%s/%d", tc.create, created.ID)
			if resp := api.Patch(path, tok, tc.patch); resp.Code != http.StatusOK {
				t.Fatalf("update = %d: %s", resp.Code, resp.Body)
			}
			if resp := api.Delete(path, tok); resp.Code != http.StatusNoContent {
				t.Fatalf("delete = %d: %s", resp.Code, resp.Body)
			}
			want := []string{tc.target + ".created:" + tc.target, tc.target + ".updated:" + tc.target, tc.target + ".deleted:" + tc.target}
			if got := log.actions(); !slices.Equal(got, want) {
				t.Fatalf("audit = %v, want %v", got, want)
			}
			for _, e := range log.evs {
				if e.OrgID != 1 || e.TargetID != fmt.Sprint(created.ID) || e.Details["name"] == nil || e.ActorID == 0 {
					t.Errorf("event %+v", e)
				}
			}
			if name := log.evs[2].Details["name"]; name != log.evs[1].Details["name"] {
				t.Errorf("deleted name %v, want the updated %v", name, log.evs[1].Details["name"])
			}
		})
	}
}
