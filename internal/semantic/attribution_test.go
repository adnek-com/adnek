package semantic

import (
	"context"
	"errors"
	"math"
	"regexp"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestAttributionWeights(t *testing.T) {
	// A journey ad → blog → direct conversion: touch 0 campaign, 1 other website, 2 direct (the converting visit).
	journey := []bool{false, false, true}
	for _, c := range []struct {
		model  string
		direct []bool
		want   []float64
	}{
		{ModelVisit, journey, []float64{0, 0, 1}},
		{ModelLastTouch, journey, []float64{0, 0, 1}},
		{ModelTimeDecay, journey, []float64{0, 0, 1}}, // no ages read: the converting visit
		{ModelFirstTouch, journey, []float64{1, 0, 0}},
		{ModelLastNonDirect, journey, []float64{0, 1, 0}},
		{ModelLastNonDirect, []bool{true, true}, []float64{0, 1}}, // all direct: the converting visit
		{ModelLastNonDirect, []bool{false, true, false}, []float64{0, 0, 1}},
		{ModelLinear, journey, []float64{1.0 / 3, 1.0 / 3, 1.0 / 3}},
		{ModelLinear, []bool{true}, []float64{1}},
		{ModelPositionBased, []bool{true}, []float64{1}},
		{ModelPositionBased, []bool{false, true}, []float64{0.5, 0.5}},
		{ModelPositionBased, journey, []float64{0.4, 0.2, 0.4}},
		{ModelPositionBased, []bool{false, false, false, false, true}, []float64{0.4, 0.2 / 3, 0.2 / 3, 0.2 / 3, 0.4}},
		{ModelFirstTouch, nil, []float64{}},
	} {
		got := attributionWeights(c.model, c.direct, nil, 7)
		sum := 0.0
		for i := range got {
			sum += got[i]
			if math.Abs(got[i]-c.want[i]) > 1e-9 {
				t.Errorf("%s %v = %v, want %v", c.model, c.direct, got, c.want)
				break
			}
		}
		if len(got) != len(c.want) || len(got) > 0 && math.Abs(sum-1) > 1e-9 {
			t.Errorf("%s %v = %v (sum %v), want %v adding up to 1", c.model, c.direct, got, sum, c.want)
		}
	}
}

// TestAttributionTimeDecay: a touch half_life days before the conversion weighs half the converting visit.
func TestAttributionTimeDecay(t *testing.T) {
	for _, c := range []struct {
		ages     []uint16
		halfLife int
		want     []float64
	}{
		{[]uint16{0}, 7, []float64{1}},
		{[]uint16{7, 0}, 7, []float64{1.0 / 3, 2.0 / 3}},
		{[]uint16{14, 7, 0}, 7, []float64{1.0 / 7, 2.0 / 7, 4.0 / 7}},
		{[]uint16{2, 1, 0}, 1, []float64{1.0 / 7, 2.0 / 7, 4.0 / 7}},
		{[]uint16{3, 3}, 30, []float64{0.5, 0.5}}, // same day: equal shares
	} {
		got := attributionWeights(ModelTimeDecay, make([]bool, len(c.ages)), c.ages, c.halfLife)
		for i := range c.want {
			if math.Abs(got[i]-c.want[i]) > 1e-9 {
				t.Errorf("ages %v half-life %d = %v, want %v", c.ages, c.halfLife, got, c.want)
				break
			}
		}
	}
}

func TestAttributionValidation(t *testing.T) {
	e := NewEngine(nil, DefaultCatalog(), 0)
	base := AttributionQuery{From: "2026-03-01", To: "2026-03-31"}
	for name, q := range map[string]AttributionQuery{
		"model":                        {Model: "data_driven"},
		"half-life":                    {Model: ModelTimeDecay, HalfLife: 91},
		"half-life without time decay": {Model: ModelLinear, HalfLife: 7},
		"dimension":                    {Dimension: "page"},
		"props":                        {Dimension: "props.plan"},
		"lookback":                     {Lookback: 60},
		"limit":                        {Limit: 5000},
		"conversion":                   {Conversion: "goal:x"},
		"range":                        {To: "2026-08-01"},
		"goal":                         {Conversion: "goal:7"}, // no goal source: unknown
	} {
		if q.From == "" {
			q.From = base.From
		}
		if q.To == "" {
			q.To = base.To
		}
		if _, err := e.Attribution(context.Background(), 1, []uint32{1}, q); !errors.Is(err, ErrInvalidQuery) {
			t.Errorf("%s: err = %v, want ErrInvalidQuery", name, err)
		}
	}
	if _, err := e.Attribution(context.Background(), 1, nil, base); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("no sites: err = %v", err)
	}
}

func TestAttributionSQLBounded(t *testing.T) {
	sql := attributionSQL("utm_source", channelStored, "type = 'order'", "toFloat64(sumIf(revenue, type = 'order'))", "org_id = ?", 90, false)
	for _, want := range []string{"groupArray(1000)", "length(t) - 49", "toIntervalDay(90)", "LIMIT 50001", "PARTITION BY vid", "x.1 >= ? AND x.1 < ?", "emptyArrayUInt16() AS ages"} {
		if !strings.Contains(sql, want) {
			t.Errorf("attribution SQL lacks %q:\n%s", want, sql)
		}
	}
	if decay := attributionSQL("utm_source", channelStored, "1", "toFloat64(0)", "org_id = ?", 30, true); !strings.Contains(decay, "dateDiff('second', x.1, cst), 86400)") || strings.Count(decay, "?") != 3 {
		t.Errorf("time decay SQL lacks the touch ages:\n%s", decay)
	}
	if n := strings.Count(sql, "?"); n != 3 {
		t.Errorf("attribution SQL has %d placeholders, want scope + period (3)", n)
	}
}

func TestCustomChannelSQL(t *testing.T) {
	rules := []sites.ChannelRule{
		{Name: "Influencer", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "Influencer"}}},
		{Name: "Paid social", Conditions: []sites.ChannelCondition{{Field: "channel", Op: "eq", Value: "social"}, {Field: "utm_source", Op: "starts_with", Value: "fb"}}},
		{Name: "Newsletter", Conditions: []sites.ChannelCondition{{Field: "referrer_host", Op: "ends_with", Value: ".substack.com"}}},
		// Hostile input: quotes, backslashes, comments and a closing paren must never reach the SQL text.
		{Name: `x'); DROP TABLE events; --`, Conditions: []sites.ChannelCondition{{Field: "utm_campaign", Op: "contains", Value: `a\' OR 1=1 --`}}},
		{Name: "Not email", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "neq", Value: "email"}}},
	}
	if err := sites.ValidateChannelRules(rules); err != nil {
		t.Fatal(err)
	}
	c := DefaultCatalog().withChannelRules(rules)
	d, args, ok := c.dimension("custom_channel")
	if !ok || len(args) != 0 || !d.session {
		t.Fatalf("custom_channel = %+v, %v, %v", d, args, ok)
	}
	want := "multiIf((lowerUTF8(utm_medium) = " + hexLiteral("influencer") + "), " + hexLiteral("Influencer") + ", " +
		"(lowerUTF8((" + channelStored + ")) = " + hexLiteral("social") + " AND startsWith(lowerUTF8(utm_source), " + hexLiteral("fb") + ")), " + hexLiteral("Paid social") + ", " +
		"(endsWith(lowerUTF8(referrer_host), " + hexLiteral(".substack.com") + ")), " + hexLiteral("Newsletter") + ", " +
		"(position(lowerUTF8(utm_campaign), " + hexLiteral(`a\' or 1=1 --`) + ") > 0), " + hexLiteral(`x'); DROP TABLE events; --`) + ", " +
		"(lowerUTF8(utm_medium) != " + hexLiteral("email") + "), " + hexLiteral("Not email") + ", " + channelStored + ")"
	if d.column != want {
		t.Errorf("custom_channel column =\n%s\nwant\n%s", d.column, want)
	}
	// Outside the trusted SQL skeleton, only hex digits appear inside the literals.
	for _, lit := range regexp.MustCompile(`unhex\('([^']*)'\)`).FindAllStringSubmatch(d.column, -1) {
		if !regexp.MustCompile(`^[0-9a-f]*$`).MatchString(lit[1]) {
			t.Errorf("literal %q is not hex", lit[1])
		}
	}
	if strings.Contains(d.column, "DROP") || strings.Contains(d.column, "OR 1=1") {
		t.Errorf("user text reached the SQL: %s", d.column)
	}
	// Without rules it is the channel; the base catalog never applies rules.
	if d, _, _ := DefaultCatalog().dimension("custom_channel"); d.column != channelStored {
		t.Errorf("custom_channel without rules = %s", d.column)
	}
	// Grouping by it compiles in session mode (the visits table) and as a filter with bound values.
	sql, qargs, err := c.Compile(1, Query{SiteIDs: []uint32{1}, From: "2026-03-01", To: "2026-03-01", Metrics: []string{"visits"},
		Dimensions: []string{"custom_channel"}, Filters: []Filter{{Dimension: "custom_channel", Op: "eq", Values: []string{"Influencer"}}}})
	if err != nil || !strings.Contains(sql, "any("+want+") AS d0") && !strings.Contains(sql, want+" AS d0") || !strings.Contains(sql, want+" = ?") {
		t.Errorf("compile = %v\n%s", err, sql)
	}
	if !containsArg(qargs, "Influencer") {
		t.Errorf("filter value not bound: %v", qargs)
	}
}

func containsArg(args []any, v string) bool {
	for _, a := range args {
		if a == v {
			return true
		}
	}
	return false
}

func TestChannelRulesDimensions(t *testing.T) {
	rules := []sites.ChannelRule{{Name: "Influencer", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "influencer"}}}}
	dims := ChannelRulesDimensions(DefaultCatalog().Dimensions(), rules)
	for _, d := range dims {
		if d.ID == "custom_channel" && !strings.Contains(d.Details, `1. utm_medium eq "influencer" → "Influencer".`) {
			t.Errorf("details = %s", d.Details)
		}
	}
	if base := DefaultCatalog().Dimensions(); strings.Contains(base[len(base)-3].Details, "This organization") {
		t.Error("ChannelRulesDimensions changed the catalog's slice")
	}
}
