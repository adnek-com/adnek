package semantic

// The Subscriptions report over the subscription events (docs/tracking/subscriptions.md): custom events named
// subscription_started, trial_started, trial_converted, subscription_renewed, subscription_cancelled and
// subscription_refunded, with the props plan and interval and their amount in the revenue column (site currency,
// converted by ingest). Counts are events in the period; MRR and active subscriptions are a proxy read at the end of
// the period: every payment (start, conversion, renewal) counts until its interval is over, normalised to a month.

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

// SubscriptionsQuery selects the period of the report.
type SubscriptionsQuery struct {
	From     string `query:"from" doc:"First day, YYYY-MM-DD, inclusive (required)."`
	To       string `query:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)."`
	Timezone string `query:"timezone" doc:"IANA timezone for the day boundaries; default: the site's."`
}

// SubscriptionFigures are the figures of one plan, or of all plans.
type SubscriptionFigures struct {
	Plan             string   `json:"plan" doc:"The plan (prop plan); empty when the events carried none. Empty in totals."`
	NewSubscriptions int64    `json:"new_subscriptions" doc:"Paid starts: subscription_started plus trial_converted in the period."`
	Trials           int64    `json:"trials" doc:"trial_started in the period."`
	TrialConversions int64    `json:"trial_conversions" doc:"trial_converted in the period."`
	TrialToPaidRate  *float64 `json:"trial_to_paid_rate" doc:"Trial conversions per trial started in the period, in percent (1 decimal); null without trials. A period proxy, not a cohort."`
	Renewals         int64    `json:"renewals" doc:"subscription_renewed in the period."`
	Cancellations    int64    `json:"cancellations" doc:"subscription_cancelled in the period (churned subscriptions)."`
	ChurnRate        *float64 `json:"churn_rate" doc:"Cancellations per active subscription at the start of the period, in percent (1 decimal); null without any."`
	Refunds          int64    `json:"refunds" doc:"subscription_refunded in the period."`
	Revenue          float64  `json:"revenue" doc:"Payments (starts, conversions, renewals) minus refunds in the period, site currency."`
	Active           int64    `json:"active" doc:"Paid subscriptions active at the end of the period: payments whose interval has not ended."`
	MRR              float64  `json:"mrr" doc:"Monthly recurring revenue proxy at the end of the period: the active payments normalised to one month (a year counts 1/12), minus refunds in their interval. Site currency, 2 decimals."`
}

// SubscriptionsReport is the Subscriptions report of one site.
type SubscriptionsReport struct {
	Totals SubscriptionFigures   `json:"totals"`
	Plans  []SubscriptionFigures `json:"plans" nullable:"false" doc:"Per plan, by MRR, then new subscriptions."`
}

// SubscriptionsFunc computes the report (Engine.Subscriptions); querylimit wraps it.
type SubscriptionsFunc func(ctx context.Context, orgID, siteID uint32, q SubscriptionsQuery) (*SubscriptionsReport, error)

// Trusted SQL of the report. until is the end of a payment's interval, monthly its amount per month.
const (
	subInterval = "props['interval']"
	subUntil    = "multiIf(" + subInterval + " = 'day', ts + INTERVAL 1 DAY, " + subInterval + " = 'week', ts + INTERVAL 1 WEEK, " +
		subInterval + " = 'quarter', ts + INTERVAL 3 MONTH, " + subInterval + " = 'year', ts + INTERVAL 1 YEAR, ts + INTERVAL 1 MONTH)"
	subMonthly = "toFloat64(revenue) * multiIf(" + subInterval + " = 'day', 365.25 / 12, " + subInterval + " = 'week', 365.25 / 12 / 7, " +
		subInterval + " = 'quarter', 1 / 3, " + subInterval + " = 'year', 1 / 12, 1)"
	subPayment = "name IN ('" + event.SubscriptionStarted + "', '" + event.TrialConverted + "', '" + event.SubscriptionRenewed + "')"
	subRefund  = "name = '" + event.SubscriptionRefunded + "'"
)

// Subscriptions computes the report of site siteID of org orgID over the query's days. It reads the events of the
// period and of the year before it (payments of yearly plans still active at its start). The caller authorizes
// the site (stats:read).
func (e *Engine) Subscriptions(ctx context.Context, orgID, siteID uint32, q SubscriptionsQuery) (*SubscriptionsReport, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	in := func(cond string) string { return "countIf(ts >= ? AND " + cond + ")" }
	sql := "SELECT props['plan'] AS plan, " +
		in("name IN ('"+event.SubscriptionStarted+"', '"+event.TrialConverted+"')") + ", " +
		in("name = '"+event.TrialStarted+"'") + ", " +
		in("name = '"+event.TrialConverted+"'") + ", " +
		in("name = '"+event.SubscriptionRenewed+"'") + ", " +
		in("name = '"+event.SubscriptionCancelled+"'") + ", " +
		in(subRefund) + ", " +
		"sumIf(toFloat64(revenue), ts >= ? AND " + subPayment + ") - sumIf(toFloat64(revenue), ts >= ? AND " + subRefund + "), " +
		"countIf(" + subPayment + " AND " + subUntil + " > ?), " +
		"countIf(" + subPayment + " AND ts < ? AND " + subUntil + " > ?), " +
		"sumIf(" + subMonthly + ", " + subPayment + " AND " + subUntil + " > ?) - sumIf(" + subMonthly + ", " + subRefund + " AND " + subUntil + " > ?) " +
		"FROM events WHERE org_id = ? AND site_id = ? AND type = 'event' AND name IN (" + placeholders(len(event.SubscriptionEvents)) + ") " +
		"AND ts >= ? AND ts < ? GROUP BY plan"
	args := []any{start, start, start, start, start, start, start, start, end, start, start, end, end, orgID, siteID}
	for _, n := range event.SubscriptionEvents {
		args = append(args, n)
	}
	args = append(args, start.AddDate(-1, 0, -1), end)

	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	defer rows.Close()
	out := &SubscriptionsReport{Plans: []SubscriptionFigures{}}
	var activeStart int64 // of all plans, for the total churn rate
	t := &out.Totals
	for rows.Next() {
		var (
			f    SubscriptionFigures
			atSt uint64
			n    [7]uint64
		)
		if err := rows.Scan(&f.Plan, &n[0], &n[1], &n[2], &n[3], &n[4], &n[5], &f.Revenue, &n[6], &atSt, &f.MRR); err != nil {
			return nil, fmt.Errorf("subscriptions: scan: %w", err)
		}
		f.NewSubscriptions, f.Trials, f.TrialConversions, f.Renewals, f.Cancellations, f.Refunds, f.Active =
			int64(n[0]), int64(n[1]), int64(n[2]), int64(n[3]), int64(n[4]), int64(n[5]), int64(n[6]) //nolint:gosec // counts
		if n == ([7]uint64{}) && atSt == 0 && f.Revenue == 0 && f.MRR == 0 {
			continue // only payments that ended before the period: nothing to show for the plan
		}
		f.rates(int64(atSt)) //nolint:gosec // a count
		out.Plans = append(out.Plans, f)
		t.NewSubscriptions += f.NewSubscriptions
		t.Trials += f.Trials
		t.TrialConversions += f.TrialConversions
		t.Renewals += f.Renewals
		t.Cancellations += f.Cancellations
		t.Refunds += f.Refunds
		t.Revenue += f.Revenue
		t.Active += f.Active
		t.MRR += f.MRR
		activeStart += int64(atSt) //nolint:gosec // a count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("subscriptions: %w", err)
	}
	t.rates(activeStart)
	slices.SortFunc(out.Plans, func(a, b SubscriptionFigures) int {
		switch {
		case a.MRR != b.MRR:
			return cmpDesc(a.MRR, b.MRR)
		case a.NewSubscriptions != b.NewSubscriptions:
			return cmpDesc(float64(a.NewSubscriptions), float64(b.NewSubscriptions))
		}
		return strings.Compare(a.Plan, b.Plan)
	})
	return out, nil
}

// rates fills the derived figures and rounds the money: trial-to-paid and churn rate (activeStart = paid
// subscriptions active at the period's start), revenue and MRR to 2 decimals.
func (f *SubscriptionFigures) rates(activeStart int64) {
	f.TrialToPaidRate, f.ChurnRate = nil, nil
	if f.Trials > 0 {
		r := round1(100 * float64(f.TrialConversions) / float64(f.Trials))
		f.TrialToPaidRate = &r
	}
	if activeStart > 0 {
		r := round1(100 * float64(f.Cancellations) / float64(activeStart))
		f.ChurnRate = &r
	}
	f.Revenue, f.MRR = cents(f.Revenue), cents(f.MRR)
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func cents(v float64) float64 { return math.Round(v*100) / 100 }
