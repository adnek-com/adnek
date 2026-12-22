package semantic

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/sites"
)

// Experiments (A/B reports, docs/tracking/README.md#experiments): a website sends the variant a visitor sees as the
// custom property exp_<name> on its pageviews or events (props.exp_checkout = "b"); the report compares one goal's
// conversion rate per variant. The unit is the visit, as in the Goals report: a visit belongs to the first variant it
// carried (visit_props.exp_<name>) and converts once. Every variant is compared with the control by its uplift and a
// two-sided two-proportion z-test. adnek assigns no variants; that stays with the website or its testing tool.

// Experiment limits and test thresholds.
const (
	ExperimentPrefix = "exp_"
	// MaxExperiments is the most experiments one report lists (most used first).
	MaxExperiments = 10
	maxVariants    = 20
	// ExperimentMinVisits and ExperimentMinConversions: below them in the control or the variant the test is not
	// run (the normal approximation needs about five conversions per group) and the status is insufficient_data.
	ExperimentMinVisits      = 100
	ExperimentMinConversions = 5
	// ExperimentAlpha is the significance level of the two-sided test.
	ExperimentAlpha = 0.05
)

// Variant statuses.
const (
	VariantControl        = "control"
	VariantInsufficient   = "insufficient_data"
	VariantNotSignificant = "not_significant"
	VariantSignificant    = "significant"
)

// ExperimentsQuery asks for the experiments of a website or app.
type ExperimentsQuery struct {
	From       string   `json:"from" doc:"First day, YYYY-MM-DD, inclusive." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To         string   `json:"to" doc:"Last day, YYYY-MM-DD, inclusive." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone   string   `json:"timezone,omitempty" doc:"IANA time zone of the day boundaries; default the site's." jsonschema:"IANA timezone of the day boundaries, default the site's."`
	GoalID     int64    `json:"goal_id" minimum:"1" doc:"The goal whose conversion rate is compared (a goal of this website or app)." jsonschema:"The goal whose conversion rate is compared (id from list_goals)."`
	Experiment string   `json:"experiment,omitempty" maxLength:"60" doc:"One experiment by name (the property exp_<name> without the prefix); default every experiment seen in the period, most used first (max 10)." jsonschema:"One experiment by name (exp_<name> without exp_); default every experiment in the range, most used first (max 10)."`
	Filters    []Filter `json:"filters,omitempty" doc:"Filters (AND, max 20) as in runQuery; they select the visits compared." jsonschema:"Filters (AND, max 20) as in query; they select the visits compared."`
}

// ExperimentVariant is one variant of an experiment.
type ExperimentVariant struct {
	Variant        string   `json:"variant" doc:"The value of exp_<name>."`
	Control        bool     `json:"control,omitempty" doc:"The baseline: the variant named control, else the first by name."`
	Visits         uint64   `json:"visits" doc:"Visits whose first value of exp_<name> was this variant."`
	Visitors       uint64   `json:"visitors" doc:"Unique visitors of those visits (cookieless visitors count once per day)."`
	Conversions    uint64   `json:"conversions" doc:"Of those visits, the ones that converted the goal."`
	ConversionRate float64  `json:"conversion_rate" doc:"conversions / visits (0-1)."`
	Uplift         *float64 `json:"uplift,omitempty" doc:"Relative change of the conversion rate against the control (0.12 = 12 % higher); absent for the control and when the control has no conversions."`
	PValue         *float64 `json:"p_value,omitempty" doc:"Two-sided p-value of the two-proportion z-test against the control; absent for the control and below the minimum sample."`
	Status         string   `json:"status" enum:"control,insufficient_data,not_significant,significant" doc:"control; insufficient_data (fewer than min_visits visits or min_conversions conversions in this variant or the control); not_significant; significant (p_value below alpha)."`
}

// Experiment is the variants of one exp_<name> property.
type Experiment struct {
	Name     string              `json:"name" doc:"The experiment name: the property without exp_."`
	Property string              `json:"property" doc:"The custom property, exp_<name>; query it as visit_props.exp_<name>."`
	Visits   uint64              `json:"visits" doc:"Visits with a variant."`
	Variants []ExperimentVariant `json:"variants" nullable:"false" doc:"The control first, then by name."`
}

// ExperimentsResult is the Experiments report.
type ExperimentsResult struct {
	GoalID         int64        `json:"goal_id"`
	MinVisits      int          `json:"min_visits" doc:"Visits a variant and the control each need before the test runs."`
	MinConversions int          `json:"min_conversions" doc:"Conversions a variant and the control each need before the test runs."`
	Alpha          float64      `json:"alpha" doc:"Significance level of the two-sided test."`
	Experiments    []Experiment `json:"experiments" nullable:"false" doc:"Experiments with at least one variant in the period."`
}

// ExperimentsFunc computes the Experiments report (Engine.Experiments); querylimit wraps it.
type ExperimentsFunc func(ctx context.Context, s Scope, q ExperimentsQuery) (*ExperimentsResult, error)

// TwoProportionZTest compares the conversion rates c1/n1 (control) and c2/n2: z is positive when the second is
// higher, p the two-sided p-value under the normal approximation with the pooled rate. ok is false when the test is
// undefined: an empty group, more conversions than visits, or a pooled rate of 0 or 1 (no variance).
func TwoProportionZTest(c1, n1, c2, n2 uint64) (z, p float64, ok bool) {
	if n1 == 0 || n2 == 0 || c1 > n1 || c2 > n2 {
		return 0, 0, false
	}
	fn1, fn2 := float64(n1), float64(n2)
	pooled := float64(c1+c2) / (fn1 + fn2)
	se := math.Sqrt(pooled * (1 - pooled) * (1/fn1 + 1/fn2))
	if se == 0 {
		return 0, 0, false
	}
	z = (float64(c2)/fn2 - float64(c1)/fn1) / se
	return z, math.Erfc(math.Abs(z) / math.Sqrt2), true
}

// compareVariant sets v's uplift, p-value and status against control.
// ponytail: each variant is tested on its own at ExperimentAlpha (no correction for several variants, no sequential
// correction for looking daily); docs say to fix the sample size first. Add Holm or a sequential test if users ask.
func compareVariant(v *ExperimentVariant, control ExperimentVariant) {
	if control.ConversionRate > 0 {
		u := round4(v.ConversionRate/control.ConversionRate - 1)
		v.Uplift = &u
	}
	v.Status = VariantInsufficient
	for _, g := range []ExperimentVariant{*v, control} {
		if g.Visits < ExperimentMinVisits || g.Conversions < ExperimentMinConversions {
			return
		}
	}
	_, p, ok := TwoProportionZTest(control.Conversions, control.Visits, v.Conversions, v.Visits)
	if !ok {
		return
	}
	p = round4(p)
	v.PValue, v.Status = &p, VariantNotSignificant
	if p < ExperimentAlpha {
		v.Status = VariantSignificant
	}
}

func round4(f float64) float64 { return math.Round(f*1e4) / 1e4 }

// assembleExperiment orders the variants (control first, then by name), picks the control and compares the rest.
func assembleExperiment(key string, variants []ExperimentVariant) Experiment {
	slices.SortFunc(variants, func(a, b ExperimentVariant) int { return cmp.Compare(a.Variant, b.Variant) })
	ci := slices.IndexFunc(variants, func(v ExperimentVariant) bool { return strings.EqualFold(v.Variant, VariantControl) })
	if ci > 0 {
		c := variants[ci]
		variants = slices.Insert(slices.Delete(variants, ci, ci+1), 0, c)
	}
	ex := Experiment{Name: strings.TrimPrefix(key, ExperimentPrefix), Property: key, Variants: variants}
	for i := range variants {
		ex.Visits += variants[i].Visits
		if variants[i].Visits > 0 {
			variants[i].ConversionRate = round4(float64(variants[i].Conversions) / float64(variants[i].Visits))
		}
	}
	if len(variants) > 0 {
		variants[0].Control, variants[0].Status = true, VariantControl
		for i := 1; i < len(variants); i++ {
			compareVariant(&variants[i], variants[0])
		}
	}
	return ex
}

// Experiments computes the Experiments report over the sites of the authorized scope s (one website or app). Every
// experiment is one semantic query (visits, visitors and the goal's conversions by visit_props.exp_<name>). Invalid
// queries wrap ErrInvalidQuery.
func (e *Engine) Experiments(ctx context.Context, s Scope, q ExperimentsQuery) (*ExperimentsResult, error) {
	ctx = scoped(ctx, s.OrgID, s.SiteIDs, s.RowFilter) // row policies (tenant.go)
	if s.OrgID == 0 || len(s.SiteIDs) == 0 {
		return nil, invalid("site_ids is required")
	}
	if err := e.cat.check(s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone}); err != nil {
		return nil, err
	}
	if q.GoalID <= 0 {
		return nil, invalid("goal_id is required")
	}
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	var keys []string
	if q.Experiment != "" {
		if !sites.PropKeyRe.MatchString(ExperimentPrefix + q.Experiment) {
			return nil, invalid("experiment must be a property name without exp_ (letters, digits, _ . -, max 60)")
		}
		keys = []string{ExperimentPrefix + q.Experiment}
	} else {
		scope, args := eventScope(s.OrgID, s.SiteIDs, start, end)
		sql := "SELECT k FROM events ARRAY JOIN mapKeys(props) AS k WHERE " + scope + " AND type IN ('pageview', 'event')" +
			" AND startsWith(k, '" + ExperimentPrefix + "') GROUP BY k ORDER BY count() DESC, k LIMIT " + strconv.Itoa(MaxExperiments)
		qctx, cancel := e.queryContext(ctx)
		err := e.scanRows(qctx, sql, args, func(scan func(...any) error) error {
			var k string
			if err := scan(&k); err != nil {
				return err
			}
			if sites.PropKeyRe.MatchString(k) {
				keys = append(keys, k)
			}
			return nil
		})
		cancel()
		if err != nil {
			return nil, fmt.Errorf("experiment keys: %w", err)
		}
	}
	goal := goalPrefix + strconv.FormatInt(q.GoalID, 10) + ":" + goalConversions
	res := &ExperimentsResult{GoalID: q.GoalID, MinVisits: ExperimentMinVisits, MinConversions: ExperimentMinConversions,
		Alpha: ExperimentAlpha, Experiments: []Experiment{}}
	for _, key := range keys {
		dim := visitPropsPrefix + key
		r, err := e.Run(ctx, s, Query{SiteIDs: s.SiteIDs, From: q.From, To: q.To, Timezone: q.Timezone, Filters: q.Filters,
			Metrics: []string{"visits", "visitors", goal}, Dimensions: []string{dim}, Limit: maxVariants + 1})
		if err != nil {
			return nil, err
		}
		col := func(id string) int { return slices.IndexFunc(r.Columns, func(c Column) bool { return c.ID == id }) }
		iv, ivis, ivr, ic := col(dim), col("visits"), col("visitors"), col(goal)
		var variants []ExperimentVariant
		for _, row := range r.Rows {
			name, _ := row[iv].(string)
			if name == "" || len(variants) == maxVariants { // visits without the property
				continue
			}
			variants = append(variants, ExperimentVariant{Variant: name, Visits: uint64(num(row[ivis])), //nolint:gosec // G115: counts
				Visitors: uint64(num(row[ivr])), Conversions: uint64(num(row[ic]))}) //nolint:gosec // G115: counts
		}
		if len(variants) > 0 {
			res.Experiments = append(res.Experiments, assembleExperiment(key, variants))
		}
	}
	return res, nil
}
