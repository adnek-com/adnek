package notify

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/pdf"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// PDF reports: the report page's and dashboards' "Download PDF" and the PDF
// attachment of scheduled reports. Queries run with the aggregate-only scope, like every notification: a PDF is
// made to be passed on.

// PDFBlock is one block of an on-demand PDF.
type PDFBlock struct {
	Kind      string   `json:"kind" enum:"kpis,chart,top" doc:"kpis: key figures with the change vs the previous period; chart: one metric over time with the previous period; top: the top rows of a dimension."`
	Title     string   `json:"title,omitempty" maxLength:"100" doc:"Heading; default from the catalog."`
	Metrics   []string `json:"metrics" nullable:"false" minItems:"1" maxItems:"8" doc:"Metric ids; a chart takes one, a top list sorts by the first."`
	Dimension string   `json:"dimension,omitempty" doc:"top: the dimension id (aggregate dimensions only)."`
	Limit     int      `json:"limit,omitempty" minimum:"0" maximum:"50" doc:"top: rows, default 10."`
}

// PDFRequest is an on-demand PDF report of one site.
type PDFRequest struct {
	Title   string            `json:"title" minLength:"1" maxLength:"200" doc:"Document title, e.g. the report name."`
	From    string            `json:"from" doc:"First day, YYYY-MM-DD, inclusive (site time zone)."`
	To      string            `json:"to" doc:"Last day, YYYY-MM-DD, inclusive. Changes compare with the same number of days before from."`
	Filters []semantic.Filter `json:"filters,omitempty" maxItems:"20" doc:"Filters of the report (aggregate dimensions only)."`
	Blocks  []PDFBlock        `json:"blocks" nullable:"false" minItems:"1" maxItems:"20"`
	// CompareFrom/CompareTo replace the default comparison (the same number of days before from).
	CompareFrom string `json:"compare_from,omitempty" required:"false" doc:"First day of the comparison period (with compare_to); default: the same number of days right before from."`
	CompareTo   string `json:"compare_to,omitempty" required:"false" doc:"Last day of the comparison period, inclusive. Another length is allowed: the chart aligns days by position and the subtitle says so."`
}

const maxPDFDays = 3660

// validatePDF checks a request against the catalog; it returns the period as windows in loc.
func validatePDF(cat *semantic.Catalog, r PDFRequest, loc *time.Location) (cur, prev Window, err error) {
	from, err1 := time.ParseInLocation(time.DateOnly, r.From, loc)
	to, err2 := time.ParseInLocation(time.DateOnly, r.To, loc)
	if err1 != nil || err2 != nil || to.Before(from) {
		return cur, prev, invalid("from and to must be days (YYYY-MM-DD), from not after to")
	}
	n := int(math.Round(to.Sub(from).Hours()/24)) + 1
	if n > maxPDFDays {
		return cur, prev, invalid("the range spans at most %d days", maxPDFDays)
	}
	if strings.TrimSpace(r.Title) == "" {
		return cur, prev, invalid("enter a title")
	}
	if cat.VisitorLevel(semantic.Query{Filters: r.Filters}) {
		return cur, prev, invalid("filters: visitor-level dimensions cannot be used in a PDF")
	}
	if len(r.Blocks) == 0 || len(r.Blocks) > 20 {
		return cur, prev, invalid("add 1 to 20 blocks")
	}
	for i, b := range r.Blocks {
		var err error
		switch b.Kind {
		case "chart":
			if len(b.Metrics) != 1 {
				err = invalid("a chart takes one metric")
			} else {
				err = checkMetrics(cat, b.Metrics)
			}
		default:
			err = validateSection(cat, Section{Kind: b.Kind, Metrics: b.Metrics, Dimension: b.Dimension, Limit: b.Limit})
		}
		if err != nil {
			return cur, prev, fmt.Errorf("block %d: %w", i+1, err)
		}
	}
	end := time.Date(to.Year(), to.Month(), to.Day()+1, 0, 0, 0, 0, loc)
	cur = Window{from, end}
	prev = Window{time.Date(from.Year(), from.Month(), from.Day()-n, 0, 0, 0, 0, loc), from}
	if r.CompareFrom != "" || r.CompareTo != "" {
		cf, err1 := time.ParseInLocation(time.DateOnly, r.CompareFrom, loc)
		ct, err2 := time.ParseInLocation(time.DateOnly, r.CompareTo, loc)
		if err1 != nil || err2 != nil || ct.Before(cf) {
			return cur, prev, invalid("compare_from and compare_to must be days (YYYY-MM-DD), compare_from not after compare_to")
		}
		if int(math.Round(ct.Sub(cf).Hours()/24))+1 > maxPDFDays {
			return cur, prev, invalid("the comparison spans at most %d days", maxPDFDays)
		}
		prev = Window{cf, time.Date(ct.Year(), ct.Month(), ct.Day()+1, 0, 0, 0, 0, loc)}
	}
	return cur, prev, nil
}

// SitePDF renders an on-demand PDF of site in lang: the request's blocks for its period vs the period before.
func (s *Service) SitePDF(ctx context.Context, site sites.Site, r PDFRequest, lang string) ([]byte, error) {
	loc, err := siteLocation(site)
	if err != nil {
		return nil, err
	}
	cur, prev, err := validatePDF(s.Catalog, r, loc)
	if err != nil {
		return nil, err
	}
	l := s.labels(ctx, site.OrgID, lang)
	f, t := days(cur.Start, cur.End, loc)
	pf, pt := days(prev.Start, prev.End, loc)
	var blocks []pdf.Block
	for _, b := range r.Blocks {
		if b.Kind == "chart" {
			if c, err := s.trend(ctx, l, site, b.Metrics[0], r.Filters, cur, prev, loc); err != nil {
				blocks = append(blocks, pdf.Block{Note: chartTitle(l, b.Metrics[0], b.Title) + ": " + errText(l.lang, err)})
			} else {
				if b.Title != "" {
					c.Title = b.Title
				}
				blocks = append(blocks, pdf.Block{Chart: c})
			}
			continue
		}
		sec := Section(b)
		blocks = append(blocks, sectionBlock(l.lang, s.section(ctx, l, site, sec, r.Filters, loc.String(), f, t, pf, pt), sec.Kind))
	}
	sub := l.t("%s · compared with %s", rangeText(l.lang, cur, loc), rangeText(l.lang, prev, loc))
	if cd, pd := cur.End.Sub(cur.Start).Round(24*time.Hour), prev.End.Sub(prev.Start).Round(24*time.Hour); cd != pd {
		sub += l.t(" (%d vs %d days, charts align day by position)", int(cd.Hours()/24), int(pd.Hours()/24))
	}
	if len(r.Filters) > 0 {
		parts := make([]string, len(r.Filters))
		for i, fl := range r.Filters {
			parts[i] = l.dimension(fl.Dimension) + " " + filterOp(l, fl.Op) + " " + strings.Join(fl.Values, ", ")
		}
		sub += l.t(" · Filter: %s", strings.Join(parts, "; "))
	}
	org, _ := s.orgName(ctx, site.OrgID, l.lang)
	return pdf.Render(pdf.Report{Title: r.Title, Subtitle: sub, Created: s.now(), Blocks: blocks, Footer: s.pdfFooter(l.lang, org, site.Name),
		PageOf: l.t("Page %d of %d")})
}

// filterOp names a filter operator in a PDF subtitle ("is", "contains").
func filterOp(l labels, op string) string {
	switch op {
	case "eq":
		return l.t("is")
	case "neq":
		return l.t("is not")
	case "contains":
		return l.t("contains")
	case "not_contains":
		return l.t("does not contain")
	case "starts_with":
		return l.t("starts with")
	case "in":
		return l.t("is one of")
	case "not_in":
		return l.t("is none of")
	}
	return strings.ReplaceAll(op, "_", " ")
}

func (s *Service) pdfFooter(lang, org, what string) string {
	return i18n.T(lang, "adnek Analytics · %s · %s · aggregated data only · %s", org, what, i18n.Date(lang, s.now().UTC(), "2 Jan 2006 15:04 UTC"))
}

// sectionBlock turns a rendered report section into PDF blocks: a KPI strip, a table or a note.
func sectionBlock(lang string, v sectionView, kind string) pdf.Block {
	if v.Error != "" {
		return pdf.Block{Note: v.Title + ": " + v.Error}
	}
	if kind == "kpis" {
		ks := make([]pdf.KPI, len(v.Rows))
		for i, r := range v.Rows {
			ks[i] = pdf.KPI{Label: r[0].Text, Value: r[1].Text, Change: r[2].Text, Tone: r[2].Tone}
		}
		if len(ks) == 0 {
			return pdf.Block{Note: i18n.T(lang, "%s: no data in this period.", v.Title)}
		}
		return pdf.Block{KPIs: ks}
	}
	t := &pdf.Table{Title: v.Title, Columns: v.Columns, Empty: i18n.T(lang, "No data in this period.")}
	for _, r := range v.Rows {
		cells := make([]pdf.Cell, len(r))
		for i, c := range r {
			cells[i] = pdf.Cell{Text: c.Text, Tone: c.Tone}
		}
		t.Rows = append(t.Rows, cells)
	}
	return pdf.Block{Table: t}
}

func chartTitle(l labels, metric, title string) string {
	if title != "" {
		return title
	}
	name, _, _ := l.metric(metric)
	return name
}

// trend queries metric over cur and prev by a bucket that fits the range (hour for one day, day up to 92 days,
// week up to 2 years, else month), zero-filled.
func (s *Service) trend(ctx context.Context, l labels, site sites.Site, metric string, filters []semantic.Filter, cur, prev Window, loc *time.Location) (*pdf.Chart, error) {
	n := cur.End.Sub(cur.Start).Hours() / 24
	kind := PeriodDay
	switch {
	case n <= 1.5:
		kind = PeriodHour
	case n > 731:
		kind = "month"
	case n > 92:
		kind = PeriodWeek
	}
	ids, err := s.members(ctx, site)
	if err != nil {
		return nil, err
	}
	series := func(w Window) ([]Window, []float64, error) {
		f, t := days(w.Start, w.End, loc)
		res, err := s.Runner.Run(ctx, scope(site.OrgID, ids...), semantic.Query{SiteIDs: ids, From: f, To: t,
			Timezone: loc.String(), Metrics: []string{metric}, Interval: kind, Filters: filters, Limit: 10000})
		if err != nil {
			return nil, nil, err
		}
		byKey := map[string]float64{}
		for _, row := range res.Rows {
			if len(row) == 2 {
				byKey[fmt.Sprint(row[0])] = number(row[1])
			}
		}
		var ws []Window
		var vs []float64
		for b := periodAt(kind, w.Start, loc); b.Start.Before(w.End); b = periodAt(kind, b.End, loc) {
			ws, vs = append(ws, b), append(vs, byKey[key(kind, b, loc)])
		}
		return ws, vs, nil
	}
	ws, vs, err := series(cur)
	if err != nil {
		return nil, err
	}
	_, pvs, err := series(prev)
	if err != nil {
		return nil, err
	}
	pvs = pvs[:min(len(pvs), len(vs))] // a longer custom comparison aligns by position: bucket i with bucket i
	name, unit, _ := l.metric(metric)
	title := map[string]string{PeriodHour: l.t("%s per hour", name), PeriodDay: l.t("%s per day", name),
		PeriodWeek: l.t("%s per week", name), "month": l.t("%s per month", name)}[kind]
	c := &pdf.Chart{Title: title, Values: vs, Previous: pvs,
		Legend: name + " " + rangeText(l.lang, cur, loc), PrevLegend: l.t("Previous period %s", rangeText(l.lang, prev, loc)),
		Format: func(v float64) string { return axisValue(l.lang, v, unit) }}
	for _, w := range ws {
		st := w.Start.In(loc)
		switch kind {
		case PeriodHour:
			c.Labels = append(c.Labels, st.Format("15:04"))
		case "month":
			c.Labels = append(c.Labels, i18n.Date(l.lang, st, "Jan 2006"))
		default:
			c.Labels = append(c.Labels, i18n.Date(l.lang, st, "2 Jan"))
		}
	}
	return c, nil
}

// axisValue is a short tick label: grouped integers, one decimal below 10, the unit as a suffix.
func axisValue(lang string, v float64, unit string) string {
	s := i18n.Number(lang, v, 0)
	if v != math.Trunc(v) {
		s = i18n.Number(lang, v, 1)
	}
	switch unit {
	case semantic.UnitPercent:
		return s + " %"
	case semantic.UnitSeconds:
		return s + " s"
	}
	return s
}

// reportPDF renders a scheduled report as one PDF: per site a heading, the trend chart, then its sections.
func (s *Service) reportPDF(org string, r Report, v reportView) ([]byte, error) {
	var blocks []pdf.Block
	for i, sv := range v.Sites {
		blocks = append(blocks, pdf.Block{Heading: sv.Name, NewPage: i > 0})
		if sv.chart != nil {
			blocks = append(blocks, pdf.Block{Chart: sv.chart})
		}
		for j, sec := range sv.Sections {
			kind := "top"
			if j < len(r.Sections) {
				kind = r.Sections[j].Kind
			}
			blocks = append(blocks, sectionBlock(v.Lang, sec, kind))
		}
	}
	return pdf.Render(pdf.Report{Title: v.Title, Subtitle: i18n.T(v.Lang, "%s · changes compare with %s", r.Name, v.Compare),
		Created: s.now(), Blocks: blocks, Footer: s.pdfFooter(v.Lang, org, r.Name), PageOf: i18n.T(v.Lang, "Page %d of %d")})
}

// reportChart is the trend chart of a scheduled report's site: its first key figure (else visitors), hourly for
// a daily report, else daily. nil when it cannot be computed (the PDF goes out without it).
func (s *Service) reportChart(ctx context.Context, l labels, r Report, site sites.Site, period Window, loc *time.Location) *pdf.Chart {
	metric := "visitors"
	for _, sec := range r.Sections {
		if sec.Kind == "kpis" && len(sec.Metrics) > 0 {
			metric = sec.Metrics[0]
			break
		}
	}
	prev := before(periodKind[r.Period], period, loc)
	c, err := s.trend(ctx, l, site, metric, nil, period, prev, loc)
	if err != nil {
		s.log().Warn("report chart failed", "org", r.OrgID, "report", r.ID, "site", site.ID, "err", err)
		return nil
	}
	return c
}
