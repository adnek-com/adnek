package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"embed"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/csvsafe"
	"github.com/adnek-com/adnek/internal/i18n"
	"github.com/adnek-com/adnek/internal/pdf"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

//go:embed email.html
var emailFS embed.FS

// The template translates its fixed text with t (i18n.T): {{t .Lang "Open the report for %s" .Site}}.
var emailTmpl = template.Must(template.New("email.html").Funcs(template.FuncMap{"t": i18n.T}).ParseFS(emailFS, "email.html"))

// Tone colours of the email (design-system light primitives, ≥ 4.5:1 on white).
var toneColor = map[string]string{"good": "#1d7d3e", "bad": "#c2272d", "neutral": "#5e646a"}

// email is a rendered message for one recipient kind; it travels in the outbox as JSON.
type email struct {
	Subject     string       `json:"subject"`
	Text        string       `json:"text"`
	HTML        string       `json:"html"`
	Attachments []attachment `json:"attachments,omitempty"`
}

type attachment struct {
	Name string `json:"name"`
	Data []byte `json:"data"`
}

// notice is what happened to an alert, independent of the channel.
type notice struct {
	lang        string // i18n.EN or i18n.DE
	Event       string // fired | resolved | test
	Org         string
	Site        sites.Site
	Alert       Alert
	Metric      string
	Rule        string
	PeriodKind  string
	Period      Window
	PeriodText  string
	Value       float64
	Previous    float64
	ValueText   string
	PrevLabel   string // "Previous day", "Typical"; empty: no comparison line (tracking_stopped)
	PrevText    string
	Threshold   string // the threshold's value or change ("100", "20 %"), the expected range, or the hours
	Limit       string // Threshold with its label: "Threshold 100", "Expected 80 – 120", "Alert after 6 h"
	LimitLabel  string // the label alone, for fact lists
	Change      string
	ChangeTone  string
	Expected    *Band       // unusual
	LastEvent   *time.Time  // tracking_stopped
	Groups      []groupLine // new_error_group: the listed groups (at most maxListed)
	MoreGroups  int         // new_error_group: groups beyond those listed
	URL         string
	SettingsURL string
}

// alertNotice describes an alert event for cur (value) with what the verdict compared it to, in lang: the previous
// period, the expected range (unusual) or the latest event (tracking_stopped).
func (s *Service) alertNotice(ctx context.Context, a Alert, site sites.Site, event string, cur Window, value float64, v verdict, loc *time.Location, lang string) notice {
	l := s.labels(ctx, a.OrgID, lang)
	name, unit, good := l.metric(a.Metric)
	org, _ := s.orgName(ctx, a.OrgID, l.lang)
	n := notice{
		lang: l.lang, Event: event, Org: org, Site: site, Alert: a, Metric: name, Rule: ruleText(l, a.AlertRule, site.Currency),
		PeriodKind: a.Period, Period: cur, PeriodText: periodText(l.lang, a.Period, cur, loc), Value: value,
		ValueText: formatValue(l.lang, value, unit, site.Currency), URL: s.siteURL(site, cur, loc, a.Filter),
		SettingsURL: strings.TrimRight(s.BaseURL, "/") + "/settings/alerts",
	}
	fmtV := func(x float64) string { return formatValue(l.lang, x, unit, site.Currency) }
	switch a.Condition {
	case TrackingStopped:
		n.Metric, n.LastEvent = l.t("Last event"), v.last
		n.PeriodText, n.ValueText = l.t("none yet"), "–"
		if v.last != nil {
			n.Period = Window{*v.last, cur.End}
			n.PeriodText = i18n.Date(l.lang, v.last.In(loc), "2 Jan 2006, 15:04") + " " + v.last.In(loc).Format("MST")
			n.ValueText = l.t("%s ago", formatValue(l.lang, cur.End.Sub(*v.last).Seconds(), semantic.UnitSeconds, ""))
			n.URL = s.siteURL(site, n.Period, loc, "")
		}
		n.Threshold = l.t("%d h", int(a.Threshold))
		n.LimitLabel, n.Limit = l.t("Alert after"), l.t("Alert after %s", n.Threshold)
	case NewErrorGroup:
		n.Metric, n.ValueText = l.t("New error groups"), formatValue(l.lang, value, semantic.UnitCount, "")
		n.LimitLabel, n.Threshold = l.t("Ignored groups"), l.t("never alert")
		n.Limit = l.t("Ignored groups never alert")
		n.Groups, n.MoreGroups = groupLines(v.groups)
	case Unusual:
		n.LimitLabel, n.Threshold = l.t("Expected"), l.t("not enough history yet")
		if v.band != nil {
			lo, hi := v.band.Low, v.band.High
			if unit == semantic.UnitCount && math.Ceil(lo) <= math.Floor(hi) { // whole counts: round inward, so a shown bound is never flagged
				lo, hi = math.Ceil(lo), math.Floor(hi)
			}
			n.Expected, n.Threshold = v.band, fmtV(lo)+l.t(" – ")+fmtV(hi)
			n.PrevLabel, n.PrevText, n.Previous = l.t("Typical"), fmtV(v.band.Typical), v.band.Typical
			n.Change, n.ChangeTone = change(l.lang, value, v.band.Typical, unit, good)
		}
		n.Limit = l.t("Expected %s", n.Threshold)
	default:
		n.Threshold = fmtV(a.Threshold)
		if a.Condition == ChangePctUp || a.Condition == ChangePctDown {
			n.Threshold = strings.TrimPrefix(n.Rule, name+" ")
		}
		n.LimitLabel, n.Limit = l.t("Threshold"), l.t("Threshold %s", n.Threshold)
		if v.prev != nil {
			n.Previous = *v.prev
			n.PrevLabel, n.PrevText = previousLabel(l.lang, a.Period), fmtV(n.Previous)
			n.Change, n.ChangeTone = change(l.lang, value, n.Previous, unit, good)
		}
	}
	return n
}

func (n notice) t(key string, args ...any) string { return i18n.T(n.lang, key, args...) }

func (n notice) subject() string {
	if n.Alert.Condition == NewErrorGroup && n.Event != EventTest {
		return n.t("New errors on %s", n.Site.Name)
	}
	if n.Alert.Condition == TrackingStopped && n.Event != EventTest {
		if n.Event == EventResolved {
			return n.t("Tracking resumed on %s", n.Site.Name)
		}
		return n.t("Tracking stopped on %s", n.Site.Name)
	}
	switch n.Event {
	case EventResolved:
		return n.t("Back to normal: %s on %s", n.Rule, n.Site.Name)
	case EventTest:
		return n.t("Test: %s on %s", n.Rule, n.Site.Name)
	}
	return n.t("Alert: %s on %s", n.Rule, n.Site.Name)
}

func (n notice) eventLabel() string {
	switch {
	case n.Event == EventTest:
		return n.t("Test message")
	case n.Alert.Condition == NewErrorGroup:
		return n.t("New errors")
	case n.Alert.Condition == TrackingStopped && n.Event == EventResolved:
		return n.t("Tracking resumed")
	case n.Alert.Condition == TrackingStopped:
		return n.t("Tracking stopped")
	case n.Event == EventResolved:
		return n.t("Back to normal")
	}
	return n.t("Alert fired")
}

func (n notice) explanation() string {
	switch {
	case n.Event == EventTest:
		return n.t("This is a test with the latest complete period. Real alerts are sent once when the condition starts to hold, and once when it is back to normal.")
	case n.Alert.Condition == NewErrorGroup:
		return n.t("These error groups appeared for the first time in this period or came back after they were resolved. You get one message per period with new errors; ignored groups never alert.")
	case n.Alert.Condition == TrackingStopped && n.Event == EventResolved:
		return n.t("Events are arriving again. You get a new alert if they stop again.")
	case n.Alert.Condition == TrackingStopped:
		return n.t("No events have arrived for %s. Check that the tracking code still runs on the website or in the app. adnek tells you once when events arrive again.", n.Threshold)
	case n.Event == EventResolved:
		return n.t("The condition no longer holds. You will get a new alert if it starts to hold again.")
	case n.Alert.Condition == Unusual:
		w := n.Alert.weeks()
		switch n.PeriodKind {
		case PeriodHour:
			return n.t("The value is outside the range expected from the same hour on the same weekday in the last %d weeks. adnek tells you when it is back to normal.", w)
		case PeriodWeek:
			return n.t("The value is outside the range expected from the last %d weeks. adnek tells you when it is back to normal.", w)
		}
		return n.t("The value is outside the range expected from the same weekday in the last %d weeks. adnek tells you when it is back to normal.", w)
	}
	return n.t("You get this alert once. adnek tells you when the value is back to normal.")
}

// comparison is the line after the limit: " · Previous day: 412 ▼ 79 %"; empty without a comparison.
func (n notice) comparison() string {
	if n.PrevLabel == "" {
		return ""
	}
	return strings.TrimRight(" · "+n.PrevLabel+": "+n.PrevText+" "+n.Change, " ")
}

// previousLabel is "Previous day" (week, hour, month).
func previousLabel(lang, kind string) string {
	switch kind {
	case PeriodHour:
		return i18n.T(lang, "Previous hour")
	case PeriodWeek:
		return i18n.T(lang, "Previous week")
	case "month":
		return i18n.T(lang, "Previous month")
	}
	return i18n.T(lang, "Previous day")
}

// alertEmail renders the alert email (HTML + text).
func (n notice) email() (email, error) {
	why := n.t("You get this because you are a recipient of the alert “%s” in %s.", n.Alert.Name, n.Org)
	data := map[string]any{
		"Lang": n.lang, "Subject": n.subject(), "Org": n.Org, "SettingsURL": n.SettingsURL, "Why": why,
		"Alert": map[string]any{
			"Lang": n.lang, "Site": n.Site.Name, "EventLabel": n.eventLabel(), "Rule": n.Rule, "Metric": n.Metric, "Period": n.PeriodText,
			"Value": n.ValueText, "Threshold": n.Limit, "PrevLabel": n.PrevLabel, "Previous": n.PrevText,
			"Change": n.Change, "ChangeColor": template.CSS(toneColor[n.ChangeTone]), "Explanation": n.explanation(), "URL": n.URL, //nolint:gosec // G203: a fixed colour from toneColor, never user input
			"Groups": n.groupTexts(), "More": n.more(),
		},
	}
	var b bytes.Buffer
	if err := emailTmpl.ExecuteTemplate(&b, "email", data); err != nil {
		return email{}, err
	}
	var groups strings.Builder
	for _, g := range n.groupTexts() {
		groups.WriteString("\n- " + g)
	}
	if m := n.more(); m != "" {
		groups.WriteString("\n" + m)
	}
	text := fmt.Sprintf("%s · %s\n\n%s\n\n%s, %s: %s\n%s%s%s\n\n%s\n\n%s: %s\n\n-- \n%s %s: %s\n%s\n",
		n.Site.Name, n.eventLabel(), n.Rule, n.Metric, n.PeriodText, n.ValueText, n.Limit,
		n.comparison(), groups.String(), n.explanation(), n.t("Open the report"), n.URL,
		why, n.t("Change or stop it in Settings"), n.SettingsURL, n.t("adnek Analytics · aggregated data only, no personal data."))
	return email{Subject: n.subject(), Text: text, HTML: b.String()}, nil
}

// slack renders an incoming-webhook message (mrkdwn).
func (n notice) slack() []byte {
	text := fmt.Sprintf("*%s* · %s\n%s: *%s* (%s%s) · %s\n<%s|%s>",
		escapeSlack(n.subject()), n.eventLabel(), escapeSlack(n.Metric), n.ValueText, n.Limit,
		n.comparison(), n.PeriodText, n.URL, n.t("Open the report"))
	if len(n.Groups) > 0 {
		var b strings.Builder
		for _, g := range n.groupTexts() {
			b.WriteString("\n• " + escapeSlack(g))
		}
		if m := n.more(); m != "" {
			b.WriteString("\n" + m)
		}
		text = strings.Replace(text, "\n<", b.String()+"\n<", 1)
	}
	b, _ := json.Marshal(map[string]any{"text": text})
	return b
}

// escapeSlack escapes Slack's control characters in user text and flattens line breaks, so user text cannot add lines.
func escapeSlack(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", "\r", " ", "\n", " ").Replace(s)
}

// teams renders a Microsoft Teams (Workflows) incoming-webhook message: an Adaptive Card 1.4.
func (n notice) teams() []byte {
	body := []any{
		map[string]any{"type": "TextBlock", "text": escapeTeams(n.Site.Name) + " · " + n.eventLabel(), "isSubtle": true, "wrap": true},
		map[string]any{"type": "TextBlock", "text": escapeTeams(n.Rule), "size": "Large", "weight": "Bolder", "wrap": true},
		map[string]any{"type": "FactSet", "facts": n.facts()},
	}
	for _, g := range n.groupTexts() { // new_error_group: sent by the website or app, so escaped
		body = append(body, map[string]any{"type": "TextBlock", "text": "- " + escapeTeams(g), "wrap": true, "spacing": "Small"})
	}
	if m := n.more(); m != "" {
		body = append(body, map[string]any{"type": "TextBlock", "text": m, "isSubtle": true, "wrap": true})
	}
	card := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4",
		"body":    body,
		"actions": []any{map[string]any{"type": "Action.OpenUrl", "title": n.t("Open the report"), "url": n.URL}},
	}
	b, _ := json.Marshal(map[string]any{"type": "message", "attachments": []any{
		map[string]any{"contentType": "application/vnd.microsoft.card.adaptive", "content": card},
	}})
	return b
}

// facts are the Teams card's fact list.
func (n notice) facts() []any {
	first := n.ValueText
	if n.Alert.Condition == TrackingStopped && n.LastEvent != nil {
		first = n.PeriodText + " · " + n.ValueText
	}
	fs := []any{map[string]any{"title": escapeTeams(n.Metric), "value": first}, map[string]any{"title": n.LimitLabel, "value": n.Threshold}}
	if n.PrevLabel != "" {
		fs = append(fs, map[string]any{"title": n.PrevLabel, "value": strings.TrimSpace(n.PrevText + " " + n.Change)})
	}
	if n.Alert.Condition != TrackingStopped { // its "period" is the last event, already the first fact
		fs = append(fs, map[string]any{"title": n.t("Period"), "value": n.PeriodText})
	}
	return fs
}

// WebhookPayload is the JSON body of generic webhooks (docs/api-and-mcp.md).
type WebhookPayload struct {
	ID        string    `json:"id"`
	Type      string    `json:"type"`
	CreatedAt time.Time `json:"created_at"`
	Org       struct {
		ID   uint32 `json:"id"`
		Name string `json:"name"`
	} `json:"org"`
	Site struct {
		ID     uint32 `json:"id"`
		Name   string `json:"name"`
		Domain string `json:"domain"`
	} `json:"site"`
	Alert struct {
		ID            int64   `json:"id"`
		Name          string  `json:"name"`
		Metric        string  `json:"metric"`
		Filter        string  `json:"filter"`
		Period        string  `json:"period"`
		Condition     string  `json:"condition"`
		Threshold     float64 `json:"threshold"`
		BaselineWeeks int     `json:"baseline_weeks,omitempty"`
		MinChange     float64 `json:"min_change,omitempty"`
		Rule          string  `json:"rule"`
	} `json:"alert"`
	Period        Window  `json:"period"`
	Value         float64 `json:"value"`
	PreviousValue float64 `json:"previous_value"`
	URL           string  `json:"url"`
	// Expected is the expected range of an unusual alert (absent while its history is too short).
	Expected *Band `json:"expected,omitempty"`
	// LastEventAt is the latest event of a tracking_stopped alert's site.
	LastEventAt *time.Time `json:"last_event_at,omitempty"`
	// ErrorGroups are the new and regressed groups of a new_error_group alert (at most 10; type, message and release
	// are untrusted text), MoreErrorGroups the number not listed.
	ErrorGroups     []groupLine `json:"error_groups,omitempty"`
	MoreErrorGroups int         `json:"more_error_groups,omitempty"`
}

// webhook renders the generic webhook body; the signature is added per attempt.
func (n notice) webhook(now time.Time) []byte {
	var p WebhookPayload
	id := make([]byte, 12)
	_, _ = rand.Read(id)
	p.ID, p.Type, p.CreatedAt = "evt_"+hex.EncodeToString(id), "alert."+n.Event, now.UTC()
	p.Org.ID, p.Org.Name = n.Site.OrgID, n.Org
	p.Site.ID, p.Site.Name, p.Site.Domain = n.Site.ID, n.Site.Name, n.Site.Domain
	a := n.Alert
	p.Alert.ID, p.Alert.Name, p.Alert.Metric, p.Alert.Filter = a.ID, a.Name, a.Metric, a.Filter
	p.Alert.Period, p.Alert.Condition, p.Alert.Threshold, p.Alert.Rule = a.Period, a.Condition, a.Threshold, n.Rule
	p.Period = Window{n.Period.Start.UTC(), n.Period.End.UTC()}
	if a.Condition == Unusual {
		p.Alert.BaselineWeeks, p.Alert.MinChange = a.weeks(), a.MinChange
	}
	p.Value, p.PreviousValue, p.URL = n.Value, n.Previous, n.URL
	p.Expected, p.LastEventAt = n.Expected, n.LastEvent
	if len(n.Groups) > 0 {
		p.ErrorGroups, p.MoreErrorGroups = n.Groups, n.MoreGroups
	}
	b, _ := json.Marshal(p)
	return b
}

// cell is a rendered table cell with an optional tone (good/bad change).
type cell struct {
	Text string
	Tone string
}

// sectionView is a rendered report section.
type sectionView struct {
	Title   string
	Columns []string
	Rows    [][]cell
	Error   string
	csv     [][]string
}

type siteView struct {
	Name, URL string
	Sections  []sectionView
	chart     *pdf.Chart // the PDF's trend chart (reports with PDF only)
}

// reportView is the data of a report email, in one language.
type reportView struct {
	Lang                 string
	Name, Title, Compare string
	Sites                []siteView
}

// renderReport runs the report's sections for period on every site of the report (aggregate scope only).
// A failing section is shown as such; the others still render.
func (s *Service) renderReport(ctx context.Context, r Report, period Window, loc *time.Location, lang string) (reportView, error) {
	kind := periodKind[r.Period]
	prev := before(kind, period, loc)
	list, err := s.Sites.SitesByIDs(ctx, r.SiteIDs)
	if err != nil {
		return reportView{}, err
	}
	l := s.labels(ctx, r.OrgID, lang)
	v := reportView{Lang: l.lang, Name: r.Name}
	cur, before := periodText(l.lang, kind, period, loc), periodText(l.lang, kind, prev, loc)
	switch r.Period {
	case Daily:
		v.Title, v.Compare = l.t("Daily report: %s", cur), l.t("the previous day (%s)", before)
	case Weekly:
		v.Title, v.Compare = l.t("Weekly report: %s", cur), l.t("the previous week (%s)", before)
	default:
		v.Title, v.Compare = l.t("Monthly report: %s", cur), l.t("the previous month (%s)", before)
	}
	f, t := days(period.Start, period.End, loc)
	pf, pt := days(prev.Start, prev.End, loc)
	for _, site := range list {
		if site.OrgID != r.OrgID {
			continue
		}
		sv := siteView{Name: site.Name, URL: s.siteURL(site, period, loc, "")}
		if r.PDF {
			sv.chart = s.reportChart(ctx, l, r, site, period, loc)
		}
		for _, sec := range r.Sections {
			sv.Sections = append(sv.Sections, s.section(ctx, l, site, sec, nil, loc.String(), f, t, pf, pt))
		}
		v.Sites = append(v.Sites, sv)
	}
	if len(v.Sites) == 0 {
		return v, invalid("none of the report's sites exists any more")
	}
	return v, nil
}

func (s *Service) section(ctx context.Context, l labels, site sites.Site, sec Section, filters []semantic.Filter, tz, f, t, pf, pt string) sectionView {
	ids, idsErr := s.members(ctx, site)
	q := semantic.Query{SiteIDs: ids, From: f, To: t, Timezone: tz, Metrics: sec.Metrics, Filters: filters}
	run := func(q semantic.Query) (*semantic.Result, error) {
		if idsErr != nil {
			return nil, idsErr
		}
		return s.Runner.Run(ctx, scope(site.OrgID, ids...), q)
	}
	var v sectionView
	if sec.Kind == "top" {
		v.Title = sec.Title
		if v.Title == "" {
			d := l.dimension(sec.Dimension)
			if l.lang == i18n.EN { // German nouns keep their capital
				d = strings.ToLower(d)
			}
			v.Title = l.t("Top %s", d)
		}
		limit := sec.Limit
		if limit == 0 {
			limit = 10
		}
		q.Dimensions, q.Limit, q.Totals = []string{sec.Dimension}, limit, true
		q.Sort = []semantic.Sort{{Field: sec.Metrics[0], Desc: true}}
		res, err := run(q)
		if err != nil {
			v.Error = errText(l.lang, err)
			return v
		}
		v.Columns = []string{l.dimension(sec.Dimension)}
		for _, m := range sec.Metrics {
			name, _, _ := l.metric(m)
			v.Columns = append(v.Columns, name)
		}
		v.csv = [][]string{append([]string{sec.Dimension}, sec.Metrics...)}
		total := number(res.Totals[sec.Metrics[0]])
		_, unit0, _ := l.metric(sec.Metrics[0])
		share := total > 0 && unit0 == semantic.UnitCount
		if share {
			v.Columns = append(v.Columns, l.t("Share"))
		}
		for _, row := range res.Rows {
			label := fmt.Sprint(row[0])
			if label == "" {
				label = l.t("Unknown")
			}
			cells := []cell{{Text: label}}
			raw := []string{csvsafe.Cell(fmt.Sprint(row[0]))} // tracked text: no live formulas in the attachment
			for i, m := range sec.Metrics {
				_, unit, _ := l.metric(m)
				val := number(row[i+1])
				cells = append(cells, cell{Text: formatValue(l.lang, val, unit, site.Currency)})
				raw = append(raw, csvNumber(val))
			}
			if share {
				cells = append(cells, cell{Text: formatValue(l.lang, number(row[1])/total*100, semantic.UnitPercent, "")})
			}
			v.Rows = append(v.Rows, cells)
			v.csv = append(v.csv, raw)
		}
		return v
	}
	v.Title = sec.Title
	if v.Title == "" {
		v.Title = l.t("Key figures")
	}
	cur, err := run(q)
	if err == nil && len(cur.Rows) != 1 {
		err = fmt.Errorf("unexpected result")
	}
	var prev *semantic.Result
	if err == nil {
		q.From, q.To = pf, pt
		prev, err = run(q)
	}
	if err != nil {
		v.Error = errText(l.lang, err)
		return v
	}
	v.Columns = []string{l.t("Metric"), l.t("Value"), l.t("Change")}
	v.csv = [][]string{{"metric", "value", "previous"}}
	for i, m := range sec.Metrics {
		name, unit, good := l.metric(m)
		c := number(cur.Rows[0][i])
		var p float64
		if len(prev.Rows) == 1 {
			p = number(prev.Rows[0][i])
		}
		text, tone := change(l.lang, c, p, unit, good)
		v.Rows = append(v.Rows, []cell{{Text: name}, {Text: formatValue(l.lang, c, unit, site.Currency)}, {Text: text, Tone: tone}})
		v.csv = append(v.csv, []string{m, csvNumber(c), csvNumber(p)})
	}
	return v
}

// csvNumber writes a number for the CSV attachments in plain decimal notation (fmt.Sprint gives 1.234567e+06), as
// the REST and MCP CSV exports do.
func csvNumber(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

// errText is a section error for readers: the limiter's busy message, else a generic one (details are logged).
func errText(lang string, err error) string {
	if strings.Contains(err.Error(), "too many concurrent queries") {
		return i18n.T(lang, "the server was busy; this section is missing")
	}
	return i18n.T(lang, "could not be computed")
}

// reportEmail renders the report email for org (HTML, text, optional CSV attachments).
func (s *Service) reportEmail(org string, r Report, v reportView) (email, error) {
	settings := strings.TrimRight(s.BaseURL, "/") + "/settings/reports"
	lang := v.Lang
	why := i18n.T(lang, "You get this because you are a recipient of the scheduled report “%s” in %s.", r.Name, org)
	data := map[string]any{
		"Lang": lang, "Subject": v.Title + " · " + r.Name, "Org": org, "SettingsURL": settings, "Why": why, "Report": v,
	}
	var b bytes.Buffer
	if err := emailTmpl.ExecuteTemplate(&b, "email", data); err != nil {
		return email{}, err
	}
	var t strings.Builder
	fmt.Fprintf(&t, "%s\n%s\n%s\n", r.Name, v.Title, i18n.T(lang, "Changes compare with %s.", v.Compare))
	var atts []attachment
	for _, sv := range v.Sites {
		fmt.Fprintf(&t, "\n== %s ==\n%s\n", sv.Name, sv.URL)
		for _, sec := range sv.Sections {
			fmt.Fprintf(&t, "\n%s\n", sec.Title)
			if sec.Error != "" {
				fmt.Fprintf(&t, "  %s\n", sec.Error)
				continue
			}
			if len(sec.Rows) == 0 {
				t.WriteString("  " + i18n.T(lang, "No data in this period.") + "\n")
			}
			for _, row := range sec.Rows {
				parts := make([]string, len(row))
				for i, c := range row {
					parts[i] = c.Text
				}
				fmt.Fprintf(&t, "  %s\n", strings.Join(parts, " · "))
			}
			if r.CSV && len(sec.csv) > 0 {
				var cb bytes.Buffer
				w := csv.NewWriter(&cb)
				_ = w.WriteAll(sec.csv)
				atts = append(atts, attachment{Name: fileName(sv.Name+"-"+sec.Title, ".csv"), Data: cb.Bytes()})
			}
		}
	}
	fmt.Fprintf(&t, "\n-- \n%s %s: %s\n%s\n", why, i18n.T(lang, "Change or stop it in Settings"), settings,
		i18n.T(lang, "adnek Analytics · aggregated data only, no personal data."))
	if r.PDF {
		b, err := s.reportPDF(org, r, v)
		if err != nil {
			return email{}, err
		}
		atts = append(atts, attachment{Name: fileName(r.Name, ".pdf"), Data: b})
	}
	return email{Subject: v.Title + " · " + r.Name, Text: t.String(), HTML: b.String(), Attachments: atts}, nil
}

// fileName makes a safe attachment name with extension ext.
func fileName(s, ext string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			b.WriteRune(c)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	n := strings.Trim(b.String(), "-")
	if n == "" {
		n = "report"
	}
	if len(n) > 80 {
		n = n[:80]
	}
	return n + ext
}

// groupTexts are the listed error groups of a new_error_group notice, one line each.
func (n notice) groupTexts() []string {
	var out []string
	for _, g := range n.Groups {
		out = append(out, g.text(n.lang))
	}
	return out
}

// more is "and 3 more error groups" when the notice lists only some of them.
func (n notice) more() string {
	if n.MoreGroups == 0 {
		return ""
	}
	return n.t("and %d more error groups", n.MoreGroups)
}
