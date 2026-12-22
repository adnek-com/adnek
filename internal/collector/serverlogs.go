package collector

// Server log parsing for the server-side ingestion (serverside.go, docs/tracking/server-logs.md): access log lines of
// nginx and Apache (combined, common, vhost_combined or a custom format string), CloudFront standard logs (W3C) and
// Cloudflare HTTP request logs (Logpush NDJSON, also what the documented Worker sends). Parsing touches the client IP,
// so it lives in the collector: the IP is only hashed into the visitor id and anonymised here.

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/bots"
	"github.com/adnek-com/adnek/internal/event"
)

// logRecord is one request of a server log.
type logRecord struct {
	ip      netip.Addr // raw client IP: hashed and anonymised by the importer, never stored
	at      time.Time
	method  string
	scheme  string // "" when the log does not say
	host    string // lower case, no port; "" when the log does not say
	uri     string // path and query
	status  int
	referer string
	ua      string
	agent   string // Signature-Agent header (Web Bot Auth), when the log carries it
	botCat  string // the CDN's verified bot category as a bots category; "" when none
	key     string // what identifies the request for the deduplication: request id, else the line
	source  string // the bot hit source: event.BotSourceCloudFront or BotSourceCloudflare; "" for other logs (BotSourceLog)
}

// Parse outcomes.
const (
	recOK      = iota
	recIgnore  // comment or empty line, not counted
	recInvalid // a line that does not match the format
)

// Predefined access log formats in nginx syntax ($variable). Apache's are the same columns.
var logFormats = map[string]string{
	"combined":       `$remote_addr $ident $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent"`,
	"common":         `$remote_addr $ident $remote_user [$time_local] "$request" $status $body_bytes_sent`,
	"vhost_combined": `$host:$server_port $remote_addr $ident $remote_user [$time_local] "$request" $status $body_bytes_sent "$http_referer" "$http_user_agent"`,
}

// logParser parses the lines of one log in one format. Not safe for concurrent use.
type logParser struct {
	format string         // auto, cloudfront or a template format
	re     *regexp.Regexp // template formats
	vars   []string       // variable of capture group i+1
	fields map[string]int // cloudfront: column of each field, from the #Fields line
}

// newLogParser returns the parser of format: auto (decided by the first line: W3C, else combined, else common),
// combined, common, vhost_combined, cloudfront, or a custom format string in nginx ($remote_addr …) or Apache
// (%h …) syntax.
func newLogParser(format string) (*logParser, error) {
	switch format {
	case "", "auto":
		return &logParser{format: "auto"}, nil
	case "cloudfront":
		return &logParser{format: format}, nil
	}
	tmpl, ok := logFormats[format]
	if !ok {
		tmpl = format
	}
	re, vars, err := compileLogFormat(tmpl)
	if err != nil {
		return nil, err
	}
	return &logParser{format: format, re: re, vars: vars}, nil
}

// apacheDirectives map Apache LogFormat directives onto nginx variables (longest first: %>s before %s).
var apacheDirectives = strings.NewReplacer(
	"%>s", "$status", "%<s", "$status", "%{Referer}i", "$http_referer", "%{User-Agent}i", "$http_user_agent",
	"%{User-agent}i", "$http_user_agent", "%{Host}i", "$http_host", "%{X-Forwarded-For}i", "$http_x_forwarded_for",
	"%{Signature-Agent}i", "$http_signature_agent", "%h", "$remote_addr", "%a", "$remote_addr", "%l", "$ident",
	"%u", "$remote_user", "%t", "[$time_local]", "%r", "$request", "%s", "$status", "%b", "$body_bytes_sent",
	"%B", "$body_bytes_sent", "%O", "$bytes_sent", "%I", "$request_length", "%v", "$host", "%V", "$host",
	"%p", "$server_port", "%D", "$request_time", "%T", "$request_time", "%U", "$uri", "%q", "$args", "%m", "$request_method",
	"%H", "$server_protocol", "%%", "%",
)

var apacheHeader = regexp.MustCompile(`%\{([A-Za-z0-9-]+)\}[io]`)

// compileLogFormat compiles a format string into an anchored regexp with one group per variable. A variable after a
// quote matches a quoted string (with \" or \x22 escapes), after [ everything up to ], else up to the next space.
// Text after the last variable is not required (logs often append fields).
func compileLogFormat(f string) (*regexp.Regexp, []string, error) {
	if !strings.Contains(f, "$") && strings.Contains(f, "%") {
		f = apacheDirectives.Replace(f)
		f = apacheHeader.ReplaceAllStringFunc(f, func(m string) string { // other headers: ignored variables
			return "$http_" + strings.ToLower(strings.ReplaceAll(apacheHeader.FindStringSubmatch(m)[1], "-", "_"))
		})
	}
	var b strings.Builder
	b.WriteString("^")
	var vars []string
	prev := byte(0)
	for i := 0; i < len(f); {
		if f[i] == '$' {
			j := i + 1
			for j < len(f) && (f[j] == '_' || f[j] >= 'a' && f[j] <= 'z' || f[j] >= 'A' && f[j] <= 'Z' || f[j] >= '0' && f[j] <= '9') {
				j++
			}
			if j > i+1 {
				switch prev {
				case '"':
					b.WriteString(`((?:[^"\\]|\\.)*)`)
				case '[':
					b.WriteString(`([^\]]*)`)
				default:
					b.WriteString(`(\S*)`)
				}
				vars = append(vars, strings.ToLower(f[i+1:j]))
				prev, i = 0, j
				continue
			}
		}
		b.WriteString(regexp.QuoteMeta(f[i : i+1]))
		prev = f[i]
		i++
	}
	if len(vars) == 0 {
		return nil, nil, errors.New("format has no variables: use combined, common, vhost_combined, cloudfront or a format string like nginx's log_format")
	}
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil, nil, fmt.Errorf("format: %w", err)
	}
	return re, vars, nil
}

// parse parses one line (without its line break).
func (lp *logParser) parse(line string) (logRecord, int) {
	line = strings.TrimRight(line, "\r\n")
	if strings.TrimSpace(line) == "" {
		return logRecord{}, recIgnore
	}
	if line[0] == '#' { // W3C directives (#Version, #Fields)
		if lp.format == "auto" {
			lp.format = "cloudfront"
		}
		if after, ok := strings.CutPrefix(line, "#Fields:"); ok && lp.format == "cloudfront" {
			lp.fields = map[string]int{}
			for i, f := range strings.Fields(after) {
				lp.fields[f] = i
			}
		}
		return logRecord{}, recIgnore
	}
	switch lp.format {
	case "cloudfront":
		return lp.parseW3C(line)
	case "auto": // the first line decides: combined, else common
		for _, f := range []string{"combined", "common"} {
			p, _ := newLogParser(f)
			if rec, res := p.parseTemplate(line); res == recOK {
				*lp = *p
				return rec, res
			}
		}
		return logRecord{}, recInvalid
	}
	return lp.parseTemplate(line)
}

func (lp *logParser) parseTemplate(line string) (logRecord, int) {
	m := lp.re.FindStringSubmatch(line)
	if m == nil {
		return logRecord{}, recInvalid
	}
	rec := logRecord{key: line}
	var xff, query string
	for i, name := range lp.vars {
		v := unescapeLog(m[i+1])
		if v == "-" {
			v = ""
		}
		switch name {
		case "remote_addr":
			rec.ip, _ = netip.ParseAddr(v)
		case "http_x_forwarded_for":
			xff = v
		case "time_local":
			rec.at, _ = time.Parse("02/Jan/2006:15:04:05 -0700", v)
		case "time_iso8601":
			rec.at, _ = time.Parse(time.RFC3339, v)
		case "msec":
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				rec.at = time.UnixMilli(int64(f * 1000))
			}
		case "request":
			parts := strings.Fields(v)
			if len(parts) >= 2 {
				rec.method, rec.uri = parts[0], parts[1]
			}
		case "request_method":
			rec.method = v
		case "request_uri":
			rec.uri = v
		case "uri":
			if rec.uri == "" {
				rec.uri = v
			}
		case "args", "query_string":
			query = v
		case "status":
			rec.status, _ = strconv.Atoi(v)
		case "http_referer":
			rec.referer = v
		case "http_user_agent":
			rec.ua = v
		case "host", "http_host", "server_name":
			if rec.host == "" {
				rec.host = cleanHost(v)
			}
		case "scheme":
			rec.scheme = v
		case "http_signature_agent":
			rec.agent = v
		}
	}
	if query != "" && !strings.Contains(rec.uri, "?") {
		rec.uri += "?" + query
	}
	if ip := firstIP(xff); ip.IsValid() { // behind a proxy, remote_addr is the proxy
		rec.ip = ip
	}
	if rec.at.IsZero() || rec.uri == "" {
		return logRecord{}, recInvalid
	}
	rec.at = rec.at.UTC()
	return rec, recOK
}

// parseW3C parses a CloudFront standard log line (tab-separated, columns from #Fields; - is empty).
func (lp *logParser) parseW3C(line string) (logRecord, int) {
	cols := strings.Split(line, "\t")
	if lp.fields == nil || len(cols) < len(lp.fields) {
		return logRecord{}, recInvalid
	}
	get := func(name string) string {
		if i, ok := lp.fields[name]; ok && i < len(cols) && cols[i] != "-" { // a name twice in #Fields: i may be past it
			return cols[i]
		}
		return ""
	}
	rec := logRecord{key: line, source: event.BotSourceCloudFront, method: get("cs-method"), scheme: get("cs-protocol"), uri: get("cs-uri-stem"),
		referer: w3cDecode(get("cs(Referer)")), ua: w3cDecode(get("cs(User-Agent)")),
		host: cleanHost(cmp.Or(get("x-host-header"), get("cs(Host)")))}
	rec.at, _ = time.Parse("2006-01-02 15:04:05", get("date")+" "+get("time"))
	rec.status, _ = strconv.Atoi(get("sc-status"))
	rec.ip, _ = netip.ParseAddr(get("c-ip"))
	if ip := firstIP(get("x-forwarded-for")); ip.IsValid() {
		rec.ip = ip
	}
	if q := get("cs-uri-query"); q != "" {
		rec.uri += "?" + q
	}
	if id := get("x-edge-request-id"); id != "" {
		rec.key = id
	}
	if rec.at.IsZero() || rec.uri == "" {
		return logRecord{}, recInvalid
	}
	return rec, recOK
}

// cfLine is a Cloudflare HTTP request log line (Logpush dataset http_requests; the Worker snippet sends the same).
type cfLine struct {
	ClientIP               string            `json:"ClientIP"`
	ClientRequestHost      string            `json:"ClientRequestHost"`
	ClientRequestMethod    string            `json:"ClientRequestMethod"`
	ClientRequestScheme    string            `json:"ClientRequestScheme"`
	ClientRequestURI       string            `json:"ClientRequestURI"`
	ClientRequestReferer   string            `json:"ClientRequestReferer"`
	ClientRequestUserAgent string            `json:"ClientRequestUserAgent"`
	EdgeResponseStatus     int               `json:"EdgeResponseStatus"`
	EdgeStartTimestamp     json.RawMessage   `json:"EdgeStartTimestamp"`
	RayID                  string            `json:"RayID"`
	VerifiedBotCategory    string            `json:"VerifiedBotCategory"`
	RequestHeaders         map[string]string `json:"RequestHeaders"`
}

// cfBotCategories map Cloudflare's verified bot categories onto bots categories; any other category is a crawler.
var cfBotCategories = map[string]string{
	"Search Engine Crawler": bots.Search, "AI Crawler": bots.AI, "AI Search": bots.AI, "AI Assistant": bots.AIUser,
	"Page Preview": bots.Preview, "Monitoring & Analytics": bots.Monitor,
}

// parseCloudflare parses one NDJSON line of Cloudflare HTTP request logs.
func parseCloudflare(line string) (logRecord, int) {
	line = strings.TrimSpace(line)
	if line == "" {
		return logRecord{}, recIgnore
	}
	var l cfLine
	if err := json.Unmarshal([]byte(line), &l); err != nil || l.ClientRequestURI == "" {
		return logRecord{}, recInvalid // also Logpush's test upload ({"content":"test"})
	}
	rec := logRecord{key: cmp.Or(l.RayID, line), source: event.BotSourceCloudflare, method: l.ClientRequestMethod, scheme: l.ClientRequestScheme,
		host: cleanHost(l.ClientRequestHost), uri: l.ClientRequestURI, status: l.EdgeResponseStatus,
		referer: l.ClientRequestReferer, ua: l.ClientRequestUserAgent, at: cfTime(l.EdgeStartTimestamp)}
	rec.ip, _ = netip.ParseAddr(l.ClientIP)
	for k, v := range l.RequestHeaders {
		if strings.EqualFold(k, "signature-agent") {
			rec.agent = v
		}
	}
	if l.VerifiedBotCategory != "" {
		rec.botCat = cmp.Or(cfBotCategories[l.VerifiedBotCategory], bots.Crawler)
	}
	if rec.at.IsZero() {
		return logRecord{}, recInvalid
	}
	return rec, recOK
}

// cfTime reads EdgeStartTimestamp in any Logpush timestamp_format: unixnano (default), unix, or rfc3339.
func cfTime(raw json.RawMessage) time.Time {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t.UTC()
		}
		raw = json.RawMessage(s) // a number in a string
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	switch {
	case err != nil || n <= 0:
		return time.Time{}
	case n > 1e17:
		return time.Unix(0, n).UTC()
	case n > 1e14:
		return time.UnixMicro(n).UTC()
	case n > 1e11:
		return time.UnixMilli(n).UTC()
	}
	return time.Unix(n, 0).UTC()
}

// unescapeLog undoes the escapes of quoted log fields: nginx \xHH, Apache \" and \\.
func unescapeLog(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		if s[i+1] == 'x' && i+3 < len(s) {
			if v, err := strconv.ParseUint(s[i+2:i+4], 16, 8); err == nil {
				b.WriteByte(byte(v))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i+1])
		i++
	}
	return b.String()
}

// w3cDecode decodes a URL-encoded CloudFront field (user agents arrive as Mozilla/5.0%20(…), some characters
// encoded twice).
func w3cDecode(s string) string {
	for range 2 {
		if !strings.Contains(s, "%") {
			break
		}
		d, err := url.PathUnescape(s)
		if err != nil {
			break
		}
		s = d
	}
	return s
}

// cleanHost lower-cases a host and drops its port and trailing dot.
func cleanHost(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(strings.Trim(h, "[]"), "."))
}

// firstIP is the first address of an X-Forwarded-For list (the client), if valid.
func firstIP(xff string) netip.Addr {
	first, _, _ := strings.Cut(xff, ",")
	ip, err := netip.ParseAddr(strings.TrimSpace(first))
	if err != nil {
		return netip.Addr{}
	}
	return ip.Unmap()
}
