package semantic

// Ecommerce metrics and product dimensions. Order and cart totals are event rows
// (type order / cart_update, columns revenue and order_id), visit counters live in the visits table (s_ord,
// s_cart, s_rev); product dimensions and item metrics read ecommerce_items ("items mode", compileItems).

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/sites"
)

// orderRevenue is the revenue of order rows in event mode, net of refunds (refund rows carry a negative revenue on
// their order's day and visit).
const orderRevenue = "toFloat64(sumIf(revenue, type IN ('order', 'refund')))"

func ecommerceMetrics() []Metric {
	const visitLevel = " Visit-level: it combines only with visit-level dimensions (channel, country, entry_page, ...)."
	const currency = " In the site currency; sites with different currencies are only queried per site (dimension site)."
	return []Metric{
		{
			ID: "revenue", Name: "Revenue", Unit: UnitCurrency, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Order revenue in the site currency.",
			Details: "Sum of the revenue (grand total) of all orders, minus their refunds: a refund lowers the revenue of its order's day, visit and channel." + currency +
				" Orders in other currencies count converted with the ECB reference rate of their day." +
				" Under product dimensions (product_sku, product_name, product_category) it is the product revenue: price × quantity of the ordered items, without tax, shipping, discounts or refunds.",
			expr: orderRevenue, sessionExpr: "toFloat64(sum(s_rev))", itemExpr: "toFloat64(sumIf(toDecimal128(price, 4) * quantity, kind = 'order'))",
		},
		{
			ID: "refunds", Name: "Refunds", Unit: UnitCount, GoodDirection: GoodDown, Class: ClassCommerce,
			Description: "Refunds booked against orders.",
			Details: "Refunds sent with type refund for a stored order, counted on the day of their order (not the day of the refund). " +
				"Per action: not combinable with visit-level metrics.",
			expr: "countIf(type = 'refund')",
		},
		{
			ID: "refunded_revenue", Name: "Refunded revenue", Unit: UnitCurrency, GoodDirection: GoodDown, Class: ClassCommerce,
			Description: "Order revenue refunded, in the site currency.",
			Details: "Sum of the refunded amounts, counted on the day of their order; revenue is already net of them." + currency +
				" Per action: not combinable with visit-level metrics.",
			expr: "toFloat64(-sumIf(revenue, type = 'refund'))",
		},
		{
			ID: "orders", Name: "Orders", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Number of ecommerce orders.",
			Details: "Orders tracked with type order (or Matomo's ec_id). A re-sent order (same site and order id) is counted once. " +
				"Under product dimensions: orders containing the product.",
			expr: "countIf(type = 'order')", sessionExpr: "sum(s_ord)", itemExpr: "uniqExactIf(order_id, kind = 'order')",
		},
		{
			ID: "average_order_value", Name: "Avg. order value", Unit: UnitCurrency, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Revenue per order.",
			Details:     "Revenue divided by orders, rounded to 2 decimals; empty without orders." + currency,
			expr:        "round(" + orderRevenue + " / countIf(type = 'order'), 2)", sessionExpr: "round(toFloat64(sum(s_rev)) / sum(s_ord), 2)",
		},
		{
			ID: "ecommerce_conversion_rate", Name: "Ecommerce conversion rate", Unit: UnitPercent, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Share of visits with an order.",
			Details:     "Visits with at least one order divided by all visits, in percent, rounded to 1 decimal." + visitLevel,
			sessionExpr: "round(100 * countIf(s_ord > 0) / count(), 1)",
		},
		{
			ID: "abandoned_carts", Name: "Abandoned carts", Unit: UnitCount, GoodDirection: GoodDown, Class: ClassCommerce,
			Description: "Visits that updated a cart but did not order.",
			Details:     "Visits with at least one cart update (cart_update, Matomo idgoal=0 without ec_id) and no order." + visitLevel,
			sessionExpr: "countIf(s_cart > 0 AND s_ord = 0)",
		},
		{
			ID: "revenue_per_visit", Name: "Revenue per visit", Unit: UnitCurrency, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Order revenue divided by visits.",
			Details:     "Revenue of the visits' orders divided by the number of visits, rounded to 2 decimals." + currency + visitLevel,
			sessionExpr: "round(toFloat64(sum(s_rev)) / count(), 2)",
		},
		{
			ID: "cart_visits", Name: "Visits with cart", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Visits with at least one cart update.",
			Details:     "First step of the cart to order funnel; visits with cart minus visits with order is about abandoned_carts." + visitLevel,
			sessionExpr: "countIf(s_cart > 0)",
		},
		{
			ID: "order_visits", Name: "Visits with order", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Visits with at least one order.",
			Details:     "Numerator of ecommerce_conversion_rate." + visitLevel,
			sessionExpr: "countIf(s_ord > 0)",
		},
		{
			ID: "products_sold", Name: "Products sold", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Units sold: the summed quantity of ordered items.",
			Details:     "Item metric: combines only with orders, revenue, product_views, product dimensions, site and an interval.",
			itemExpr:    "sumIf(quantity, kind = 'order')",
		},
		{
			ID: "product_views", Name: "Product views", Unit: UnitCount, GoodDirection: GoodUp, Class: ClassCommerce,
			Description: "Views of product pages.",
			Details:     "Tracked with product_view (or Matomo's setEcommerceView). Item metric: same combination rules as products_sold.",
			itemExpr:    "countIf(kind = 'view')",
		},
	}
}

func ecommerceDimensions() []Dimension {
	item := func(id, name, desc, col string) Dimension {
		return Dimension{ID: id, Name: name, Description: desc, Type: "string", Class: ClassCommerce, column: col, item: true,
			Details: "Product dimension: reads ordered, carted and viewed items. Combines only with revenue, orders, products_sold, product_views, site and an interval."}
	}
	return []Dimension{
		item("product_sku", "Product SKU", "Stock keeping unit of a product, as sent by the shop.", "sku"),
		item("product_name", "Product name", "Name of a product, as sent by the shop.", "name"),
		item("product_category", "Product category", "Category of a product (the first one if several were sent).", "category"),
	}
}

// itemsQuery reports whether q reads ecommerce_items: a product dimension or filter, or an item-only metric.
func (c *Catalog) itemsQuery(q Query) bool {
	ids := slices.Clone(q.Dimensions)
	for _, f := range q.Filters {
		ids = append(ids, f.Dimension)
	}
	for _, id := range ids {
		if d, _, ok := c.dimension(id); ok && d.item {
			return true
		}
	}
	return slices.ContainsFunc(q.Metrics, func(id string) bool {
		m, ok := c.metricByID[id]
		return ok && m.itemExpr != "" && m.expr == "" && m.sessionExpr == ""
	})
}

// compileItems compiles an items-mode query over ecommerce_items: product dimensions, site and an interval,
// item metrics only. Bounds and limits are validated by compile.
func (c *Catalog) compileItems(orgID uint32, q Query, start, end time.Time, loc *time.Location, tz string, limit int) (*compiled, error) {
	const mix = "%s %q cannot be combined with product dimensions or products_sold/product_views; " +
		"item queries take product_sku, product_name, product_category and site, and revenue, orders, products_sold, product_views"
	var (
		sel, group []string
		cols       []Column
		alias      = map[string]string{}
	)
	if q.Interval != "" {
		f, ok := intervalExpr[q.Interval]
		if !ok {
			return nil, invalid("interval must be one of hour, day, week, month")
		}
		sel, group = append(sel, fmt.Sprintf(f, "ts", "'"+tz+"'")+" AS t"), append(group, "t")
		cols = append(cols, Column{ID: "date", Kind: "time", Type: "datetime"})
		alias["date"] = "t"
	}
	itemDim := func(id string) (Dimension, error) {
		d, _, ok := c.dimension(id)
		switch {
		case !ok:
			return d, invalid("unknown dimension %q", id)
		case !d.item && id != "site":
			return d, invalid(mix, "dimension", id)
		}
		return d, nil
	}
	for i, id := range q.Dimensions {
		d, err := itemDim(id)
		if err != nil {
			return nil, err
		}
		if _, dup := alias[id]; dup {
			return nil, invalid("duplicate dimension %q", id)
		}
		a := "d" + strconv.Itoa(i)
		sel, group = append(sel, d.column+" AS "+a), append(group, a)
		cols = append(cols, Column{ID: id, Kind: "dimension", Type: "string"})
		alias[id] = a
	}
	for i, id := range q.Metrics {
		m, ok := c.metricByID[id]
		switch {
		case !ok && strings.HasPrefix(id, goalPrefix) || ok && m.itemExpr == "":
			return nil, invalid(mix, "metric", id)
		case !ok:
			return nil, invalid("unknown metric %q", id)
		}
		if _, dup := alias[id]; dup {
			return nil, invalid("duplicate metric %q", id)
		}
		a := "m" + strconv.Itoa(i)
		sel = append(sel, m.itemExpr+" AS "+a)
		cols = append(cols, Column{ID: id, Kind: "metric", Type: "number"})
		alias[id] = a
	}
	where, args := eventScope(orgID, q.SiteIDs, start, end)
	for _, f := range q.Filters {
		if _, err := itemDim(f.Dimension); err != nil {
			return nil, err
		}
		_, cond, fargs, err := c.filterSQL(f, "", nil)
		if err != nil {
			return nil, err
		}
		where += " AND " + cond
		args = append(args, fargs...)
	}
	order, err := orderBy(q, alias)
	if err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("SELECT " + strings.Join(sel, ", ") + " FROM ecommerce_items WHERE " + where)
	if len(group) > 0 {
		b.WriteString(" GROUP BY " + strings.Join(group, ", "))
		if q.Totals {
			b.WriteString(" WITH TOTALS")
		}
	}
	b.WriteString(" ORDER BY " + order + " LIMIT " + strconv.Itoa(limit))
	return &compiled{sql: b.String(), args: args, columns: cols, interval: q.Interval, loc: loc, totals: q.Totals, grouped: len(group) > 0}, nil
}

// orderBy returns the ORDER BY list of q over the selected aliases (default: date ascending with an interval,
// else the first metric descending).
func orderBy(q Query, alias map[string]string) (string, error) {
	var order []string
	for _, s := range q.Sort {
		a, ok := alias[s.Field]
		if !ok {
			return "", invalid("sort field %q must be a selected metric, dimension or date", s.Field)
		}
		dir := " ASC"
		if s.Desc {
			dir = " DESC"
		}
		order = append(order, a+dir)
	}
	switch {
	case len(order) > 0:
	case q.Interval != "":
		order = []string{"t ASC"}
	default:
		order = []string{"m0 DESC"}
	}
	return strings.Join(order, ", "), nil
}

// SiteSource resolves sites in memory (e.g. *sites.Registry): the engine reads their currencies.
type SiteSource interface {
	Lookup(ctx context.Context, id uint32) (sites.Site, bool)
}

// UseSites lets the engine reject currency amounts summed across sites with different currencies.
func (e *Engine) UseSites(s SiteSource) { e.sites = s }

// checkCurrency rejects a query that sums currency metrics over sites with different currencies, unless each row
// is one site (dimension site, no totals). Without a SiteSource it checks nothing.
func (e *Engine) checkCurrency(ctx context.Context, q Query) error {
	if e.sites == nil || len(q.SiteIDs) < 2 || !slices.ContainsFunc(q.Metrics, func(id string) bool {
		m, _ := e.cat.metric(id)
		return m.Unit == UnitCurrency

	}) {
		return nil
	}
	var curs []string
	for _, id := range q.SiteIDs {
		if s, ok := e.sites.Lookup(ctx, id); ok && !slices.Contains(curs, s.Currency) {
			curs = append(curs, s.Currency)
		}
	}
	if len(curs) > 1 && (!slices.Contains(q.Dimensions, "site") || q.Totals) {
		slices.Sort(curs)
		return invalid("the sites use different currencies (%s): query revenue per site (dimension site, without totals) or one currency at a time",
			strings.Join(curs, ", "))
	}
	return nil
}

// Order is one tracked order: totals in the site currency and its line items. It carries no visit or visitor
// data on purpose.
type Order struct {
	OrderID  string      `json:"order_id"`
	Time     time.Time   `json:"time"`
	Revenue  float64     `json:"revenue"`
	Subtotal float64     `json:"subtotal"`
	Tax      float64     `json:"tax"`
	Shipping float64     `json:"shipping"`
	Discount float64     `json:"discount"`
	Currency string      `json:"currency"`
	Items    []OrderItem `json:"items" nullable:"false"`
	// Refunded is the amount refunded on the order (site currency, positive); Revenue is before refunds.
	Refunded float64 `json:"refunded"`
	// OriginalCurrency and OriginalRevenue: the order as sent, when its currency was not the site's ("" and 0 otherwise).
	OriginalCurrency string  `json:"original_currency"`
	OriginalRevenue  float64 `json:"original_revenue"`
}

// OrderItem is one line of an order.
type OrderItem struct {
	SKU      string  `json:"sku"`
	Name     string  `json:"name"`
	Category string  `json:"category"`
	Price    float64 `json:"price"`
	Quantity uint32  `json:"quantity"`
}

// MaxOrders bounds one Orders call.
const MaxOrders = 500

// OrdersQuery selects the orders of one site: days in the site's (or the given) time zone, newest first.
type OrdersQuery struct {
	From     string `query:"from" doc:"First day, YYYY-MM-DD, inclusive (required)."`
	To       string `query:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)."`
	Timezone string `query:"timezone" doc:"IANA timezone for the day boundaries; default: the site's."`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"50" doc:"Max orders, newest first."`
}

// OrdersFunc lists orders (Engine.Orders); querylimit wraps it.
type OrdersFunc func(ctx context.Context, orgID, siteID uint32, q OrdersQuery) ([]Order, error)

// Orders lists the newest orders of site siteID of org orgID in the query's days, at most q.Limit (1..MaxOrders),
// with their items. The caller authorizes the site (stats:read).
func (e *Engine) Orders(ctx context.Context, orgID, siteID uint32, q OrdersQuery) ([]Order, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	limit := q.Limit
	if limit < 1 || limit > MaxOrders {
		return nil, invalid("limit must be 1-%d", MaxOrders)
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	s := Scope{OrgID: orgID}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	// Refunds carry their order's time, so they fall in the same range.
	rows, err := e.conn.Query(ctx, "SELECT order_id, anyIf(ts, type = 'order') AS t, toFloat64(anyIf(revenue, type = 'order')), "+
		"toFloat64(anyIf(revenue_subtotal, type = 'order')), toFloat64(anyIf(revenue_tax, type = 'order')), "+
		"toFloat64(anyIf(revenue_shipping, type = 'order')), toFloat64(anyIf(revenue_discount, type = 'order')), anyIf(currency, type = 'order'), "+
		"toFloat64(-sumIf(revenue, type = 'refund')), anyIf(original_currency, type = 'order'), toFloat64(anyIf(original_revenue, type = 'order')) "+
		"FROM events WHERE org_id = ? AND site_id = ? AND ts >= ? AND ts < ? AND type IN ('order', 'refund') "+
		"GROUP BY order_id HAVING countIf(type = 'order') > 0 ORDER BY t DESC, order_id LIMIT ?", s.OrgID, siteID, start, end, limit)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	out := []Order{}
	byID := map[string]int{}
	ids := []any{s.OrgID, siteID}
	for rows.Next() {
		var o Order
		if err := rows.Scan(&o.OrderID, &o.Time, &o.Revenue, &o.Subtotal, &o.Tax, &o.Shipping, &o.Discount, &o.Currency,
			&o.Refunded, &o.OriginalCurrency, &o.OriginalRevenue); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("list orders: scan: %w", err)
		}
		o.Items = []OrderItem{}
		byID[o.OrderID] = len(out)
		out = append(out, o)
		ids = append(ids, o.OrderID)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil || len(out) == 0 {
		return out, err
	}
	// Items of a re-sent order collapse on merge (ecommerce_items key); any() per SKU reads one copy before that.
	items, err := e.conn.Query(ctx, "SELECT order_id, sku, any(name), any(category), toFloat64(any(price)), any(quantity) "+
		"FROM ecommerce_items WHERE org_id = ? AND site_id = ? AND kind = 'order' AND order_id IN ("+placeholders(len(ids)-2)+") "+
		"GROUP BY order_id, sku ORDER BY order_id, sku", ids...)
	if err != nil {
		return nil, fmt.Errorf("list order items: %w", err)
	}
	defer items.Close()
	for items.Next() {
		var id string
		var it OrderItem
		if err := items.Scan(&id, &it.SKU, &it.Name, &it.Category, &it.Price, &it.Quantity); err != nil {
			return nil, fmt.Errorf("list order items: scan: %w", err)
		}
		if i, ok := byID[id]; ok {
			out[i].Items = append(out[i].Items, it)
		}
	}
	return out, items.Err()
}
