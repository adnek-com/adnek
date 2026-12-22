package semantic

import (
	"reflect"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

// TestCompileWidget: each widget type gets its queries by role; a map of a country breaks down its regions, a goals
// widget the first active goals, and base's slices are never shared with the queries.
func TestCompileWidget(t *testing.T) {
	base := Query{SiteIDs: []uint32{3}, Timezone: "UTC", Filters: []Filter{{Dimension: "device_type", Op: "eq", Values: []string{"mobile"}}}}
	period, prev := sites.Range{From: "2026-03-01", To: "2026-03-31"}, &sites.Range{From: "2026-02-01", To: "2026-02-28"}

	ts := CompileWidget(sites.Widget{Type: sites.WidgetTimeseries, Metrics: []string{"visits"}, Interval: "day"}, base, period, prev, nil)
	if ts.Current == nil || ts.Series == nil || ts.Series.Interval != "day" || ts.PreviousSeries == nil || ts.PreviousSeries.From != prev.From || ts.Previous != nil {
		t.Errorf("timeseries: %+v", ts)
	}

	m := CompileWidget(sites.Widget{Type: sites.WidgetMap, Metrics: []string{"visitors"}, Geo: "DE"}, base, period, nil, nil).Current
	if m == nil || !reflect.DeepEqual(m.Dimensions, []string{"region"}) || len(m.Filters) != 2 || m.Filters[1].Values[0] != "DE" ||
		m.Sort[0] != (Sort{Field: "visitors", Desc: true}) || len(base.Filters) != 1 {
		t.Errorf("map of a country: %+v (base filters %v)", m, base.Filters)
	}

	goals := []sites.Goal{{ID: 1, Archived: true}, {ID: 2}, {ID: 3}, {ID: 4}}
	g := CompileWidget(sites.Widget{Type: sites.WidgetGoals, Limit: 2}, base, period, prev, goals)
	want := []string{"goal:2:conversions", "goal:2:conversion_rate", "goal:3:conversions", "goal:3:conversion_rate"}
	if len(g.Goals) != 2 || g.Goals[0].ID != 2 || g.Current == nil || !reflect.DeepEqual(g.Current.Metrics, want) || g.Previous == nil {
		t.Errorf("goals: %+v", g)
	}
	if none := CompileWidget(sites.Widget{Type: sites.WidgetGoals, Limit: 2}, base, period, prev, nil); none.Current != nil {
		t.Errorf("goals widget without goals: %+v", none)
	}
}
