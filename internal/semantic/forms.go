package semantic

// Form analytics over the form events (event.TypeForm, docs/tracking/forms-and-media.md): per form and page load the
// tracker sends a view, a start (first field touched), then a submit or an abandon that carries one prop per field,
// f.<field> = "ms,hesitation,focuses,corrections,invalid,position". Counts are events in the period; aggregates only.

import (
	"context"
	"fmt"
	"math"

	"github.com/adnek-com/adnek/internal/event"
)

// FormsQuery selects the period of the forms report and, optionally, one form with its fields.
type FormsQuery struct {
	From     string `query:"from" json:"from" doc:"First day, YYYY-MM-DD, inclusive (required)." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `query:"to" json:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string `query:"timezone" json:"timezone,omitempty" doc:"IANA timezone for the day boundaries; default: the site's." jsonschema:"IANA timezone of the day boundaries, default the site's."`
	Form     string `query:"form" json:"form,omitempty" maxLength:"200" doc:"One form (its name in forms): the report then lists only it, with its fields." jsonschema:"One form (form from an earlier call): only it, with its per-field funnel."`
}

// FormRow are the figures of one form.
type FormRow struct {
	Form             string   `json:"form" doc:"The form: its data-adnek-form, id or name attribute, else form<N> by its position on the page."`
	Page             string   `json:"page" doc:"The path it was viewed on most often."`
	Views            uint64   `json:"views" doc:"Page loads on which the form came into view."`
	Starters         uint64   `json:"starters" doc:"Page loads on which one of its fields was focused or changed (or a submit was tried)."`
	StartRate        *float64 `json:"start_rate" doc:"starters / views in percent (1 decimal); null without views."`
	Submissions      uint64   `json:"submissions" doc:"Submits (one per page load)."`
	Abandons         uint64   `json:"abandons" doc:"Started forms left without a submit: the page was left or the form removed."`
	ConversionRate   *float64 `json:"conversion_rate" doc:"submissions / starters in percent (1 decimal); null without starters."`
	AvgSecondsSubmit *float64 `json:"avg_seconds_to_submit" doc:"Average seconds from the start to the submit (1 decimal); null without submissions."`
}

// FormField are the figures of one field of a form, over its submitted and abandoned page loads.
type FormField struct {
	Field                string   `json:"field" doc:"The field: its name, id or label (characters other than letters, digits, . and - become _)."`
	Position             uint32   `json:"position" doc:"Its position in the form (order of the fields)."`
	Reached              uint64   `json:"reached" doc:"Submitted or abandoned forms in which the field was focused or changed."`
	DropOffs             uint64   `json:"drop_offs" doc:"Abandoned forms whose last touched field this was."`
	DropOffRate          *float64 `json:"drop_off_rate" doc:"drop_offs / reached in percent (1 decimal); null when not reached."`
	AvgSeconds           *float64 `json:"avg_seconds" doc:"Average seconds the field was focused, per form that reached it (1 decimal)."`
	AvgHesitationSeconds *float64 `json:"avg_hesitation_seconds" doc:"Average seconds from the first focus to the first input (1 decimal); null when nobody typed."`
	Refocuses            uint64   `json:"refocuses" doc:"Focuses after the first one, summed: people coming back to the field."`
	Corrections          uint64   `json:"corrections" doc:"Deletions while typing, summed."`
	Invalid              uint64   `json:"invalid" doc:"Times the browser reported the field invalid on a submit attempt."`
}

// FormsReport is the forms report of one site.
type FormsReport struct {
	Forms  []FormRow   `json:"forms" nullable:"false" doc:"Per form, by views (at most 500); with form, only that one."`
	Fields []FormField `json:"fields,omitempty" doc:"With form: its fields in form order (at most 100), the per-field funnel."`
}

// FormsFunc computes the report (Engine.Forms); querylimit wraps it.
type FormsFunc func(ctx context.Context, orgID, siteID uint32, q FormsQuery) (*FormsReport, error)

const formAction = "props['" + event.PropAction + "']"

// Forms computes the forms report of site siteID of org orgID over the query's days. The caller authorizes the site
// (stats:read).
func (e *Engine) Forms(ctx context.Context, orgID, siteID uint32, q FormsQuery) (*FormsReport, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	where := "org_id = ? AND site_id = ? AND type = '" + event.TypeForm + "' AND ts >= ? AND ts < ?"
	args := []any{orgID, siteID, start, end}
	if q.Form != "" {
		where += " AND name = ?"
		args = append(args, q.Form)
	}
	ctx, cancel := e.queryContext(ctx)
	defer cancel()

	act := func(a string) string { return "countIf(" + formAction + " = '" + a + "')" }
	rows, err := e.conn.Query(ctx, "SELECT name, topK(1)(path)[1], "+act("view")+", "+act("start")+", "+act("submit")+", "+
		act("abandon")+", avgIf(value, "+formAction+" = 'submit') FROM events WHERE "+where+
		" GROUP BY name ORDER BY 3 DESC, 4 DESC, name LIMIT 500", args...)
	if err != nil {
		return nil, fmt.Errorf("forms: %w", err)
	}
	defer rows.Close()
	out := &FormsReport{Forms: []FormRow{}}
	for rows.Next() {
		var (
			r   FormRow
			avg float64
		)
		if err := rows.Scan(&r.Form, &r.Page, &r.Views, &r.Starters, &r.Submissions, &r.Abandons, &avg); err != nil {
			return nil, fmt.Errorf("forms: scan: %w", err)
		}
		r.StartRate, r.ConversionRate = pct(float64(r.Starters), float64(r.Views)), pct(float64(r.Submissions), float64(r.Starters))
		if r.Submissions > 0 {
			r.AvgSecondsSubmit = ptr(round1(avg))
		}
		out.Forms = append(out.Forms, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("forms: %w", err)
	}
	if q.Form == "" {
		return out, nil
	}
	out.Fields, err = e.formFields(ctx, where, args)
	return out, err
}

// formFields reads the per-field props of one form's submits and abandons (where, args select its events).
func (e *Engine) formFields(ctx context.Context, where string, args []any) ([]FormField, error) {
	rows, err := e.conn.Query(ctx, "SELECT field, min(pos), countIf(focuses > 0), countIf(dropped), avgIf(ms, focuses > 0), avg(hes), "+
		"sum(toUInt64(greatest(focuses, 1) - 1)), sum(corr), sum(inv) FROM (SELECT substring(k, 3) AS field, splitByChar(',', props[k]) AS v, "+
		"toUInt64OrZero(v[1]) AS ms, toUInt64OrNull(v[2]) AS hes, toUInt64OrZero(v[3]) AS focuses, toUInt64OrZero(v[4]) AS corr, "+
		"toUInt64OrZero(v[5]) AS inv, toUInt32OrZero(v[6]) AS pos, "+formAction+" = 'abandon' AND props['"+event.PropLast+"'] = field AS dropped "+
		"FROM events ARRAY JOIN arrayFilter(x -> startsWith(x, '"+event.PropField+"'), mapKeys(props)) AS k WHERE "+where+
		" AND "+formAction+" IN ('submit', 'abandon')) GROUP BY field ORDER BY min(pos), field LIMIT 100", args...)
	if err != nil {
		return nil, fmt.Errorf("form fields: %w", err)
	}
	defer rows.Close()
	out := []FormField{}
	for rows.Next() {
		var (
			f       FormField
			ms      float64
			hes     *float64
			refocus uint64
		)
		if err := rows.Scan(&f.Field, &f.Position, &f.Reached, &f.DropOffs, &ms, &hes, &refocus, &f.Corrections, &f.Invalid); err != nil {
			return nil, fmt.Errorf("form fields: scan: %w", err)
		}
		f.Refocuses, f.DropOffRate = refocus, pct(float64(f.DropOffs), float64(f.Reached))
		if f.Reached > 0 {
			f.AvgSeconds = ptr(round1(ms / 1000))
		}
		if hes != nil && !math.IsNaN(*hes) {
			f.AvgHesitationSeconds = ptr(round1(*hes / 1000))
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func ptr[T any](v T) *T { return &v }
