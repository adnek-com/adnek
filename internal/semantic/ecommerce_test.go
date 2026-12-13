package semantic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/adnek-com/adnek/internal/sites"
)

func TestCompileEcommerce(t *testing.T) {
	c := DefaultCatalog()
	q := func(f func(*Query)) Query {
		q := Query{SiteIDs: []uint32{1}, From: "2026-01-01", To: "2026-01-31"}
		f(&q)
		return q
	}
	for _, tc := range []struct {
		name    string
		q       Query
		wantSQL string
		args    int
	}{
		{"order totals count visits", q(func(q *Query) { q.Metrics = []string{"revenue", "orders", "average_order_value"} }),
			"SELECT toFloat64(sum(s_rev)) AS m0, sum(s_ord) AS m1, round(toFloat64(sum(s_rev)) / sum(s_ord), 2) AS m2 FROM " + sessionsFrom("") + " ORDER BY m0 DESC LIMIT 100", 10},
		{"visit-level metrics read the visits table",
			q(func(q *Query) {
				q.Metrics = []string{"ecommerce_conversion_rate", "abandoned_carts", "revenue_per_visit", "revenue", "cart_visits", "order_visits"}
				q.Dimensions = []string{"channel"}
			}),
			"SELECT d0, round(100 * countIf(s_ord > 0) / count(), 1) AS m0, countIf(s_cart > 0 AND s_ord = 0) AS m1, round(toFloat64(sum(s_rev)) / count(), 2) AS m2, " +
				"toFloat64(sum(s_rev)) AS m3, countIf(s_cart > 0) AS m4, countIf(s_ord > 0) AS m5 FROM " + sessionsFrom("", channelStored) + " GROUP BY d0 ORDER BY m0 DESC LIMIT 100", 0},
		{"items mode by product", q(func(q *Query) {
			q.Metrics = []string{"revenue", "products_sold", "orders", "product_views"}
			q.Dimensions = []string{"product_sku", "product_name"}
			q.Filters = []Filter{{Dimension: "product_category", Op: "eq", Values: []string{"Mugs"}}}
			q.Totals = true
		}),
			"SELECT sku AS d0, name AS d1, toFloat64(sumIf(toDecimal128(price, 4) * quantity, kind = 'order')) AS m0, sumIf(quantity, kind = 'order') AS m1, " +
				"uniqExactIf(order_id, kind = 'order') AS m2, countIf(kind = 'view') AS m3 FROM ecommerce_items " +
				"WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? AND category = ? GROUP BY d0, d1 WITH TOTALS ORDER BY m0 DESC LIMIT 100", 5},
		{"item metric alone, per day and site", q(func(q *Query) {
			q.Metrics, q.Dimensions, q.Interval, q.Timezone = []string{"products_sold"}, []string{"site"}, "day", "Europe/Berlin"
		}),
			"SELECT toDate(ts, 'Europe/Berlin') AS t, toString(site_id) AS d0, sumIf(quantity, kind = 'order') AS m0 FROM ecommerce_items " +
				"WHERE org_id = ? AND site_id IN (?) AND ts >= ? AND ts < ? GROUP BY t, d0 ORDER BY t ASC LIMIT 100", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql, args, err := c.Compile(7, tc.q)
			if err != nil {
				t.Fatal(err)
			}
			if sql != tc.wantSQL {
				t.Errorf("sql:\n got %s\nwant %s", sql, tc.wantSQL)
			}
			if tc.args > 0 && len(args) != tc.args {
				t.Errorf("args %v, want %d", args, tc.args)
			}
			if args[0] != uint32(7) && tc.args > 0 {
				t.Errorf("first arg %v, want the org id", args[0])
			}
		})
	}
}

func TestCompileEcommerceRejects(t *testing.T) {
	c := DefaultCatalog()
	for _, tc := range []struct {
		name string
		q    Query
		want string
	}{
		{"visitors by product", Query{Metrics: []string{"visitors"}, Dimensions: []string{"product_name"}}, `metric "visitors"`},
		{"products sold by channel", Query{Metrics: []string{"products_sold"}, Dimensions: []string{"channel"}}, `dimension "channel"`},
		{"goal metric by product", Query{Metrics: []string{"goal:1:conversions"}, Dimensions: []string{"product_sku"}}, `metric "goal:1:conversions"`},
		{"product filter with visits", Query{Metrics: []string{"visits"}, Filters: []Filter{{Dimension: "product_sku", Op: "eq", Values: []string{"a"}}}}, `metric "visits"`},
		{"page filter on items", Query{Metrics: []string{"product_views"}, Filters: []Filter{{Dimension: "page", Op: "eq", Values: []string{"/"}}}}, `dimension "page"`},
		{"bad sort", Query{Metrics: []string{"products_sold"}, Sort: []Sort{{Field: "visits"}}}, "sort field"},
		{"conversion rate by page", Query{Metrics: []string{"ecommerce_conversion_rate"}, Dimensions: []string{"page"}}, "visit-level"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.q.SiteIDs, tc.q.From, tc.q.To = []uint32{1}, "2026-01-01", "2026-01-02"
			_, _, err := c.Compile(1, tc.q)
			if !errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want ErrInvalidQuery naming %s", err, tc.want)
			}
		})
	}
}

type fakeSiteSource map[uint32]string // site → currency

func (f fakeSiteSource) Lookup(_ context.Context, id uint32) (sites.Site, bool) {
	c, ok := f[id]
	return sites.Site{ID: id, Currency: c}, ok
}

func TestCheckCurrency(t *testing.T) {
	e := NewEngine(nil, DefaultCatalog(), 0)
	mixed := Query{SiteIDs: []uint32{1, 2}, Metrics: []string{"visits", "revenue"}}
	if err := e.checkCurrency(context.Background(), mixed); err != nil {
		t.Errorf("without a site source nothing is checked: %v", err)
	}
	e.UseSites(fakeSiteSource{1: "EUR", 2: "USD", 3: "EUR"})
	for _, tc := range []struct {
		name string
		q    Query
		ok   bool
	}{
		{"mixed currencies", mixed, false},
		{"mixed with totals", Query{SiteIDs: []uint32{1, 2}, Metrics: []string{"average_order_value"}, Dimensions: []string{"site"}, Totals: true}, false},
		{"per site", Query{SiteIDs: []uint32{1, 2}, Metrics: []string{"revenue_per_visit"}, Dimensions: []string{"site"}}, true},
		{"same currency", Query{SiteIDs: []uint32{1, 3}, Metrics: []string{"revenue"}}, true},
		{"no money metric", Query{SiteIDs: []uint32{1, 2}, Metrics: []string{"orders"}}, true},
	} {
		err := e.checkCurrency(context.Background(), tc.q)
		if (err == nil) != tc.ok || (err != nil && (!errors.Is(err, ErrInvalidQuery) || !strings.Contains(err.Error(), "EUR, USD"))) {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}

func TestCatalogEcommerceMetadata(t *testing.T) {
	c := DefaultCatalog()
	for id, want := range map[string]struct{ unit, dir string }{
		"revenue": {UnitCurrency, GoodUp}, "average_order_value": {UnitCurrency, GoodUp}, "revenue_per_visit": {UnitCurrency, GoodUp},
		"abandoned_carts": {UnitCount, GoodDown}, "ecommerce_conversion_rate": {UnitPercent, GoodUp}, "products_sold": {UnitCount, GoodUp},
	} {
		if m := c.metricByID[id]; m.Unit != want.unit || m.GoodDirection != want.dir {
			t.Errorf("%s: %s/%s, want %s/%s", id, m.Unit, m.GoodDirection, want.unit, want.dir)
		}
	}
	if !c.metricByID["abandoned_carts"].session() || c.metricByID["revenue"].session() || c.metricByID["products_sold"].session() {
		t.Error("abandoned_carts is visit-level; revenue (event mode) and products_sold (items) are not")
	}
	for _, id := range []string{"product_sku", "product_name", "product_category"} {
		if d := c.dimByID[id]; !d.item || d.Sensitivity != SensitivityAggregate {
			t.Errorf("%s: %+v", id, d)
		}
	}
}
