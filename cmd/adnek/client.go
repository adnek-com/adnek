package main

// API client commands (login, sites, query, export, goals, annotate, realtime, import-logs): they talk to any adnek instance over
// the REST API with a token, so they need no database access and work from a laptop or a CI job.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/adnek-com/adnek/internal/api"
	"github.com/adnek-com/adnek/internal/csvsafe"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

const clientUsage = `API client (any instance; token from "adnek login" or ADNEK_URL + ADNEK_TOKEN):
  adnek login --url https://analytics.example.com   (token from ADNEK_TOKEN or stdin; checked, then saved 0600)
  adnek logout
  adnek sites list [--format table|csv|json]
  adnek query --site 1 --metrics visitors,visits [--dimensions page] [--from YYYY-MM-DD --to YYYY-MM-DD]
              [--interval day] [--filter "country eq DE"]... [--limit 100] [--timezone TZ] [--format table|csv|json]
  adnek export (query flags) --format csv|tsv|xlsx [-o FILE]
  adnek goals list --site 1 [--format table|csv|json]
  adnek goals create --site 1 --name NAME --match path_equals|path_starts_with|path_contains|path_matches|event_name|... [--value /thanks] [--revenue 9.90]
  adnek annotate --site 1 --note "Deploy v1.2" [--day YYYY-MM-DD] [--end-day YYYY-MM-DD] [--private]
  adnek realtime --site 1 [--format table|json]
  adnek import-logs [--site 1] [--format auto|combined|common|vhost_combined|cloudfront|"FORMAT"] [--pageviews=false] FILE|-
              (server access log, plain or .gz; needs a token with ingest:write)
  Dates default to the last 30 days (today included). Exit codes: 0 ok, 1 error, 2 usage,
  3 not logged in / token rejected or lacking a permission, 4 not found.
`

// stdin is read by login; a variable for tests.
var stdin io.Reader = os.Stdin

// errHelpShown: a subcommand printed its own help (exit 0, no global usage).
var errHelpShown = errors.New("help shown")

// clientConfig is the saved login (cli.json in the user config dir).
type clientConfig struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// clientConfigPath is a variable so tests can point it at a temp dir.
var clientConfigPath = func() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "adnek", "cli.json"), nil
}

// exitError carries a process exit code (main uses it).
type exitError struct {
	code int
	msg  string
}

func (e *exitError) Error() string { return e.msg }
func (e *exitError) ExitCode() int { return e.code }

// apiError is a non-2xx answer; its exit code follows the status.
func apiError(res *http.Response, body []byte) error {
	var p huma.ErrorModel
	msg := strings.TrimSpace(string(body))
	if json.Unmarshal(body, &p) == nil && (p.Detail != "" || p.Title != "") {
		msg = p.Detail
		if msg == "" {
			msg = p.Title
		}
		for _, d := range p.Errors {
			msg += "; " + strings.TrimPrefix(d.Location+": ", ": ") + d.Message
		}
	}
	if len(msg) > 500 {
		msg = msg[:500]
	}
	code := 1
	switch res.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		code = 3
	case http.StatusNotFound:
		code = 4
	}
	return &exitError{code, fmt.Sprintf("%s %s: %d %s", res.Request.Method, res.Request.URL.Path, res.StatusCode, msg)}
}

type client struct {
	base, token, ua string
	hc              *http.Client
}

func newClient(base, token string) *client {
	return &client{base: strings.TrimRight(base, "/"), token: token, ua: "adnek-cli/" + version,
		hc: &http.Client{Timeout: 2 * time.Minute}}
}

// loadClient builds a client from ADNEK_URL/ADNEK_TOKEN, falling back to the saved login.
func loadClient() (*client, error) {
	var cfg clientConfig
	if p, err := clientConfigPath(); err == nil {
		if b, err := os.ReadFile(p); err == nil { //nolint:gosec // our own config file
			_ = json.Unmarshal(b, &cfg)
		}
	}
	if v := os.Getenv("ADNEK_URL"); v != "" {
		cfg.URL = v
	}
	if v := os.Getenv("ADNEK_TOKEN"); v != "" {
		cfg.Token = v
	}
	if cfg.URL == "" || cfg.Token == "" {
		return nil, &exitError{3, "not logged in: run `adnek login --url URL` or set ADNEK_URL and ADNEK_TOKEN"}
	}
	return newClient(cfg.URL, cfg.Token), nil
}

// call sends a request (body as JSON unless nil) and returns the response body of a 2xx answer.
func (c *client) call(ctx context.Context, method, path string, body any) ([]byte, http.Header, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, nil, err
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r) //nolint:gosec // G704: the CLI calls the server the user configured (--url/ADNEK_URL), not request input
	if err != nil {
		return nil, nil, &exitError{2, fmt.Sprintf("invalid URL %q: %v", c.base, err)}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.hc.Do(req) //nolint:gosec // G704: the CLI calls the server the user configured (--url/ADNEK_URL), not request input
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256<<20))
	if err != nil {
		return nil, nil, err
	}
	if res.StatusCode/100 != 2 {
		return nil, nil, apiError(res, b)
	}
	return b, res.Header, nil
}

func (c *client) getJSON(ctx context.Context, method, path string, body, out any) ([]byte, error) {
	b, _, err := c.call(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber() // print numbers exactly as the server sent them
	if err := d.Decode(out); err != nil {
		return nil, fmt.Errorf("unexpected response from %s: %w", path, err)
	}
	return b, nil
}

// clientFlags creates a flag set whose -h prints a synopsis and the flags, then exits 0.
func clientFlags(name, synopsis string, stderr io.Writer) *flag.FlagSet {
	fs := newFlags(name, stderr)
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: adnek %s\n\nFlags:\n", synopsis)
		fs.PrintDefaults()
	}
	return fs
}

func clientParse(fs *flag.FlagSet, args []string) error {
	err := parse(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		return errHelpShown
	}
	return err
}

func formatFlag(fs *flag.FlagSet, allowed ...string) *string {
	return fs.String("format", allowed[0], "output format: "+strings.Join(allowed, ", "))
}

func checkFormat(f string, allowed ...string) error {
	for _, a := range allowed {
		if f == a {
			return nil
		}
	}
	return fmt.Errorf("%w: --format must be one of %s", errUsage, strings.Join(allowed, ", "))
}

func siteFlag(fs *flag.FlagSet) *uint {
	return fs.Uint("site", 0, "site id (required; see `adnek sites list`)")
}

func needSite(id uint) (uint32, error) {
	if id == 0 || id > 1<<32-1 {
		return 0, fmt.Errorf("%w: --site is required", errUsage)
	}
	return uint32(id), nil
}

// ---- login / logout

func login(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("login", "login --url URL   (token from ADNEK_TOKEN or stdin)", stderr)
	u := fs.String("url", "", "base URL of the adnek instance, e.g. https://analytics.example.com")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	pu, err := url.Parse(*u)
	if *u == "" || err != nil || (pu.Scheme != "https" && pu.Scheme != "http") || pu.Host == "" {
		return fmt.Errorf("%w: --url must be an http(s) URL", errUsage)
	}
	if pu.Scheme == "http" && !isLoopback(pu.Hostname()) {
		_, _ = fmt.Fprintln(stderr, "warning: plain http sends the token unencrypted; use https")
	}
	token := os.Getenv("ADNEK_TOKEN")
	if token == "" {
		if f, ok := stdin.(*os.File); ok {
			if st, err := f.Stat(); err == nil && st.Mode()&os.ModeCharDevice != 0 {
				_, _ = fmt.Fprint(stderr, "API token (Settings › API tokens): ")
			}
		}
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		token = strings.TrimSpace(line)
	}
	if token == "" {
		return fmt.Errorf("%w: no token (pipe it to stdin or set ADNEK_TOKEN)", errUsage)
	}
	c := newClient(*u, token)
	var out api.SitesOutput
	if _, err := c.getJSON(ctx, http.MethodGet, "/api/v1/sites", nil, &out.Body); err != nil {
		return fmt.Errorf("token check failed: %w", err)
	}
	p, err := clientConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(clientConfig{URL: c.base, Token: token}, "", "  ")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(p, 0o600) // WriteFile keeps the mode of an existing file
	_, err = fmt.Fprintf(stdout, "logged in to %s (%d sites readable); saved to %s\n", c.base, len(out.Body.Sites), p)
	return err
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func logout(args []string, stdout, stderr io.Writer) error {
	if err := clientParse(clientFlags("logout", "logout   (deletes the saved login)", stderr), args); err != nil {
		return err
	}
	p, err := clientConfigPath()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, err = fmt.Fprintln(stdout, "logged out")
	return err
}

// ---- output

// writeRows prints header + rows as an aligned table or CSV; JSON prints raw (the API response) indented.
func writeRows(w io.Writer, format string, header []string, rows [][]string, raw []byte) error {
	switch format {
	case "json":
		var buf bytes.Buffer
		if err := json.Indent(&buf, raw, "", "  "); err != nil {
			return err
		}
		buf.WriteByte('\n')
		_, err := buf.WriteTo(w)
		return err
	case "csv":
		cw := csv.NewWriter(w)
		_ = cw.Write(header)
		for _, r := range rows { // values come from tracked data: no live formulas in a spreadsheet
			for i := range r {
				r[i] = csvsafe.Text(r[i])
			}
		}
		_ = cw.WriteAll(rows) // flushes
		return cw.Error()
	default:
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, strings.ToUpper(strings.Join(header, "\t")))
		for _, r := range rows {
			for i := range r { // a tab or newline in a value would break the columns
				r[i] = strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(r[i])
			}
			_, _ = fmt.Fprintln(tw, strings.Join(r, "\t"))
		}
		return tw.Flush()
	}
}

func cell(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case *float64:
		if x == nil {
			return ""
		}
		return strconv.FormatFloat(*x, 'f', -1, 64)
	case *time.Time:
		if x == nil {
			return ""
		}
		return x.UTC().Format(time.RFC3339)
	default:
		return fmt.Sprint(x)
	}
}

// ---- sites

func sitesCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || args[0] != "list" { //nolint:gosec // G602 false positive: length checked first
		return fmt.Errorf("%w: usage: adnek sites list", errUsage)
	}
	fs := clientFlags("sites list", "sites list [--format table|csv|json]", stderr)
	format := formatFlag(fs, "table", "csv", "json")
	if err := clientParse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) >= 1 after the check above
		return err
	}
	if err := checkFormat(*format, "table", "csv", "json"); err != nil {
		return err
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var out api.SitesOutput
	raw, err := c.getJSON(ctx, http.MethodGet, "/api/v1/sites", nil, &out.Body)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(out.Body.Sites))
	for _, s := range out.Body.Sites {
		rows = append(rows, []string{cell(s.ID), cell(s.OrgID), s.Name, s.Kind, s.Domain, s.Timezone, cell(s.LastEventAt)})
	}
	return writeRows(stdout, *format, []string{"id", "org_id", "name", "kind", "domain", "timezone", "last_event_at"}, rows, raw)
}

// ---- query / export

type filterList []semantic.Filter

func (f *filterList) String() string { return fmt.Sprint(*f) }

// Set parses "dimension op value"; in/not_in take a comma-separated list.
func (f *filterList) Set(s string) error {
	parts := strings.SplitN(strings.TrimSpace(s), " ", 3)
	if len(parts) != 3 || parts[2] == "" {
		return errors.New(`want "dimension op value", e.g. "country eq DE" or "page contains /blog"`)
	}
	vals := []string{parts[2]}
	if parts[1] == "in" || parts[1] == "not_in" {
		vals = strings.Split(parts[2], ",")
	}
	*f = append(*f, semantic.Filter{Dimension: parts[0], Op: parts[1], Values: vals})
	return nil
}

type queryFlags struct {
	sites, metrics, dims, from, to, interval, tz *string
	limit                                        *int
	filters                                      filterList
}

func addQueryFlags(fs *flag.FlagSet) *queryFlags {
	q := &queryFlags{
		sites:    fs.String("site", "", "site id(s), comma-separated (required)"),
		metrics:  fs.String("metrics", "", "metric ids, comma-separated, e.g. visitors,visits,pageviews (required; see GET /api/v1/catalog)"),
		dims:     fs.String("dimensions", "", "dimension ids to group by, comma-separated, e.g. page,country"),
		from:     fs.String("from", "", "first day YYYY-MM-DD (default 29 days before --to)"),
		to:       fs.String("to", "", "last day YYYY-MM-DD, inclusive (default today)"),
		interval: fs.String("interval", "", "time bucket: hour, day, week or month (adds a date column)"),
		tz:       fs.String("timezone", "", "IANA time zone for day boundaries, e.g. Europe/Berlin (default UTC)"),
		limit:    fs.Int("limit", 0, "max rows (server default 100, max 10000)"),
	}
	fs.Var(&q.filters, "filter", `filter "dimension op value", repeatable; op: eq, neq, contains, not_contains, starts_with, in, not_in`)
	return q
}

func list(s string) []string {
	var out []string
	for f := range strings.SplitSeq(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (q *queryFlags) build(now time.Time) (semantic.Query, error) {
	ids, err := parseSiteIDs(*q.sites)
	if err != nil || len(ids) == 0 {
		return semantic.Query{}, fmt.Errorf("%w: --site is required (one or more site ids)", errUsage)
	}
	if *q.metrics == "" {
		return semantic.Query{}, fmt.Errorf("%w: --metrics is required", errUsage)
	}
	to := *q.to
	if to == "" {
		to = now.Format(time.DateOnly)
	}
	t, err := time.Parse(time.DateOnly, to)
	if err != nil {
		return semantic.Query{}, fmt.Errorf("%w: --to must be YYYY-MM-DD", errUsage)
	}
	from := *q.from
	if from == "" {
		from = t.AddDate(0, 0, -29).Format(time.DateOnly)
	} else if _, err := time.Parse(time.DateOnly, from); err != nil {
		return semantic.Query{}, fmt.Errorf("%w: --from must be YYYY-MM-DD", errUsage)
	}
	return semantic.Query{SiteIDs: ids, From: from, To: to, Timezone: *q.tz, Metrics: list(*q.metrics),
		Dimensions: list(*q.dims), Interval: *q.interval, Filters: q.filters, Limit: *q.limit}, nil
}

func queryCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("query", "query --site 1 --metrics visitors,visits [--dimensions page] [flags]", stderr)
	qf := addQueryFlags(fs)
	format := formatFlag(fs, "table", "csv", "json")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	if err := checkFormat(*format, "table", "csv", "json"); err != nil {
		return err
	}
	q, err := qf.build(time.Now())
	if err != nil {
		return err
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var res semantic.Result
	raw, err := c.getJSON(ctx, http.MethodPost, "/api/v1/query", q, &res)
	if err != nil {
		return err
	}
	header := make([]string, len(res.Columns))
	for i, col := range res.Columns {
		header[i] = col.ID
	}
	rows := make([][]string, len(res.Rows))
	for i, r := range res.Rows {
		rows[i] = make([]string, len(r))
		for j, v := range r {
			rows[i][j] = cell(v)
		}
	}
	return writeRows(stdout, *format, header, rows, raw)
}

func exportCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("export", "export --site 1 --metrics visitors --dimensions page --format xlsx -o report.xlsx", stderr)
	qf := addQueryFlags(fs)
	format := fs.String("format", "csv", "file format: csv, tsv or xlsx")
	out := fs.String("o", "", "output file (default stdout)")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	if err := checkFormat(*format, "csv", "tsv", "xlsx"); err != nil {
		return err
	}
	q, err := qf.build(time.Now())
	if err != nil {
		return err
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	b, h, err := c.call(ctx, http.MethodPost, "/api/v1/query/export?format="+*format, q)
	if err != nil {
		return err
	}
	if h.Get("X-adnek-Truncated") == "true" {
		_, _ = fmt.Fprintln(stderr, "warning: result cut at 10,000 rows; narrow the range or add filters")
	}
	if *out == "" {
		_, err = stdout.Write(b)
		return err
	}
	// Reports are the user's own files: normal permissions.
	return os.WriteFile(*out, b, 0o644) //nolint:gosec // see above
}

// ---- goals

func goalsCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 || (args[0] != "list" && args[0] != "create") { //nolint:gosec // G602 false positive: length checked first
		return fmt.Errorf("%w: usage: adnek goals list|create --site N", errUsage)
	}
	if args[0] == "create" { //nolint:gosec // G602 false positive: length checked first
		return goalCreate(ctx, args[1:], stdout, stderr) //nolint:gosec // G602 false positive: len(args) >= 1 after the check above
	}
	fs := clientFlags("goals list", "goals list --site 1 [--format table|csv|json]", stderr)
	site := siteFlag(fs)
	format := formatFlag(fs, "table", "csv", "json")
	if err := clientParse(fs, args[1:]); err != nil { //nolint:gosec // G602 false positive: len(args) >= 1 after the check above
		return err
	}
	id, err := needSite(*site)
	if err != nil {
		return err
	}
	if err := checkFormat(*format, "table", "csv", "json"); err != nil {
		return err
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var out api.GoalsOutput
	raw, err := c.getJSON(ctx, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d/goals", id), nil, &out.Body)
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(out.Body.Goals))
	for _, g := range out.Body.Goals {
		rows = append(rows, []string{cell(g.ID), g.Name, g.MatchType, g.MatchValue, cell(g.Value), cell(g.Archived)})
	}
	return writeRows(stdout, *format, []string{"id", "name", "match_type", "match_value", "revenue", "archived"}, rows, raw)
}

func goalCreate(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("goals create", "goals create --site 1 --name Signup --match path_equals --value /welcome [--revenue 9.90]", stderr)
	site := siteFlag(fs)
	name := fs.String("name", "", "display name, unique per site (required)")
	match := fs.String("match", "", "path_equals, path_starts_with, path_contains, path_matches, event_name, visit_duration, pages_per_visit or manual (required)")
	value := fs.String("value", "", "path, event name, seconds or pageviews to match (not for manual)")
	revenue := fs.String("revenue", "", "revenue per conversion in the site currency")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	id, err := needSite(*site)
	if err != nil {
		return err
	}
	if *name == "" || *match == "" {
		return fmt.Errorf("%w: --name and --match are required", errUsage)
	}
	body := api.GoalFields{Name: *name, MatchType: *match, MatchValue: *value}
	if *revenue != "" {
		v, err := strconv.ParseFloat(*revenue, 64)
		if err != nil || v < 0 {
			return fmt.Errorf("%w: --revenue must be a number >= 0", errUsage)
		}
		body.Value = &v
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var g sites.Goal
	if _, err := c.getJSON(ctx, http.MethodPost, fmt.Sprintf("/api/v1/sites/%d/goals", id), body, &g); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, g.ID) // the new id alone, for scripts
	return err
}

// ---- annotate

func annotateCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("annotate", `annotate --site 1 --note "Deploy v1.2" [--day YYYY-MM-DD] [--end-day YYYY-MM-DD] [--private]`, stderr)
	site := siteFlag(fs)
	note := fs.String("note", "", "the note, 1-500 characters (required)")
	day := fs.String("day", "", "day in the site time zone (default today)")
	end := fs.String("end-day", "", "last day of a range, inclusive")
	private := fs.Bool("private", false, "only you see it (default: everyone who can read the site; needs annotations:write)")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	id, err := needSite(*site)
	if err != nil {
		return err
	}
	if strings.TrimSpace(*note) == "" {
		return fmt.Errorf("%w: --note is required", errUsage)
	}
	if *day == "" {
		*day = time.Now().Format(time.DateOnly)
	}
	vis := "org"
	if *private {
		vis = "private"
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var a api.Annotation
	body := api.AnnotationFields{SiteID: id, Day: *day, EndDay: *end, Note: *note, Visibility: vis}
	if _, err := c.getJSON(ctx, http.MethodPost, "/api/v1/annotations", body, &a); err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, a.ID)
	return err
}

// ---- realtime

func realtimeCmd(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := clientFlags("realtime", "realtime --site 1 [--format table|json]", stderr)
	site := siteFlag(fs)
	format := formatFlag(fs, "table", "json")
	if err := clientParse(fs, args); err != nil {
		return err
	}
	id, err := needSite(*site)
	if err != nil {
		return err
	}
	if err := checkFormat(*format, "table", "json"); err != nil {
		return err
	}
	c, err := loadClient()
	if err != nil {
		return err
	}
	var rt semantic.Realtime
	raw, err := c.getJSON(ctx, http.MethodGet, fmt.Sprintf("/api/v1/sites/%d/realtime", id), nil, &rt)
	if err != nil {
		return err
	}
	if *format == "json" {
		return writeRows(stdout, "json", nil, nil, raw)
	}
	var pv uint64
	for _, m := range rt.Minutes {
		pv += m.Pageviews
	}
	_, _ = fmt.Fprintf(stdout, "visitors (5 min): %d\nvisits (5 min): %d\npageviews (30 min): %d\n",
		rt.VisitorsNow, rt.VisitsNow, pv)
	for _, top := range []struct {
		name string
		rows []semantic.RealtimeRow
	}{{"page", rt.TopPages}, {"channel", rt.TopChannels}, {"country", rt.TopCountries}} {
		if len(top.rows) == 0 {
			continue
		}
		rows := make([][]string, len(top.rows))
		for i, r := range top.rows {
			v := r.Value
			if v == "" { // empty channel: direct / none; empty country: unknown
				v = map[string]string{"channel": "(direct)", "country": "(unknown)"}[top.name]
			}
			rows[i] = []string{v, cell(r.Visitors)}
		}
		_, _ = fmt.Fprintln(stdout)
		if err := writeRows(stdout, "table", []string{top.name, "visitors"}, rows, nil); err != nil {
			return err
		}
	}
	return nil
}
