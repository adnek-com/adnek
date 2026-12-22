package collector

// Matomo-compatible tracking endpoint: GET/POST /matomo.php and /piwik.php, single requests (query string,
// form body, sendBeacon) and bulk tracking ({"requests":["?idsite=…",…]}). The parameters are mapped onto
// adnek events and then go through the same validation, privacy rules and publishing as POST /api/event.
// Concepts follow Matomo's tracking HTTP API; no Matomo code is used.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/adnek-com/adnek/internal/event"
)

// gif1x1 is a transparent 1×1 GIF, Matomo's default answer for image requests (send_image != 0).
var gif1x1 = []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00," +
	"\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")

func (c *Collector) matomoRoutes(mux *http.ServeMux) {
	for _, p := range []string{"/matomo.php", "/piwik.php"} {
		mux.HandleFunc("GET "+p, c.handleMatomo)
		mux.HandleFunc("POST "+p, c.handleMatomo)
		mux.HandleFunc("OPTIONS "+p, func(w http.ResponseWriter, r *http.Request) {
			setMatomoCORS(w.Header(), r)
			w.WriteHeader(http.StatusNoContent)
		})
		mux.HandleFunc(p, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Allow", "GET, POST, OPTIONS")
			http.Error(w, http.StatusText(http.StatusMethodNotAllowed), http.StatusMethodNotAllowed)
		})
	}
}

// setMatomoCORS echoes the Origin with credentials allowed: matomo.js posts with XHR withCredentials, and a
// "*" answer makes the browser report a failure, after which matomo.js resends the hit as a GET image
// (double count). Safe here: the endpoint reads only the opt-out cookie and answers no visitor data.
func setMatomoCORS(h http.Header, r *http.Request) {
	h.Add("Vary", "Origin")
	if o := r.Header.Get("Origin"); o != "" {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Allow-Credentials", "true")
	} else {
		h.Set("Access-Control-Allow-Origin", "*")
	}
	h.Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	h.Set("Access-Control-Allow-Headers", "Content-Type")
	h.Set("Access-Control-Max-Age", "86400")
}

func (c *Collector) handleMatomo(w http.ResponseWriter, r *http.Request) {
	setMatomoCORS(w.Header(), r)
	body, ok := readBody(w, r, srcMatomo)
	if !ok {
		return
	}
	reqs, bulk, err := parseMatomo(r.URL.RawQuery, body)
	if err != nil {
		eventsTotal.WithLabelValues(srcMatomo, "invalid").Inc()
		problem(w, http.StatusBadRequest, "Invalid payload", err.Error())
		return
	}

	// A bulk request keeps its valid requests (as Matomo does); a single invalid request is a 400. An opted-out
	// visitor's requests are answered like tracked ones and dropped (the bot check is per request, on its ua).
	early := earlyDrop(r, false) // optout.go
	ps := make([]payload, 0, len(reqs))
	invalid := 0
	var firstErr error
	for _, q := range reqs {
		p, reason, err := fromMatomo(r, q)
		if err == nil && reason == "" {
			if reason = early; reason == "" {
				err = c.validateOne(r.Context(), &p)
			}
		}
		switch {
		case err != nil:
			invalid++
			firstErr = cmp.Or(firstErr, err)
		case reason != "":
			drop(srcMatomo, reason, 1)
		default:
			ps = append(ps, p)
		}
	}
	if invalid > 0 {
		eventsTotal.WithLabelValues(srcMatomo, "invalid").Add(float64(invalid))
		if !bulk {
			problem(w, http.StatusBadRequest, "Invalid payload", firstErr.Error())
			return
		}
	}
	if !c.publish(w, r, ps, srcMatomo) {
		return
	}
	switch {
	case bulk:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "tracked": len(reqs) - invalid, "invalid": invalid})
	case reqs[0].Get("send_image") == "0":
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Content-Type", "image/gif")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(gif1x1)
	}
}

// parseMatomo returns the tracking requests of an HTTP request: one from the query string merged with a
// form body (body wins, like PHP's $_POST over $_GET), or 1..maxEvents from a bulk JSON body.
// ponytail: bulk entries as query strings only (what matomo.js and the SDKs send); Matomo's rarer
// array-of-objects form is a 400 until someone needs it.
func parseMatomo(rawQuery string, body []byte) ([]url.Values, bool, error) {
	body = bytes.TrimSpace(body)
	if len(body) > 0 && body[0] == '{' {
		var b struct {
			Requests []string `json:"requests"`
		}
		if err := json.Unmarshal(body, &b); err != nil || len(b.Requests) == 0 {
			return nil, true, errors.New(`bulk body must be {"requests":["?idsite=…&rec=1…",…]}`)
		}
		if len(b.Requests) > maxEvents {
			return nil, true, fmt.Errorf("bulk request must contain 1 to %d requests", maxEvents)
		}
		reqs := make([]url.Values, len(b.Requests))
		for i, s := range b.Requests {
			_, qs, _ := strings.Cut(s, "?")
			reqs[i], _ = url.ParseQuery(qs) // lenient like PHP: keep what parses
		}
		return reqs, true, nil
	}
	q, _ := url.ParseQuery(rawQuery)
	form, _ := url.ParseQuery(string(body))
	maps.Copy(q, form)
	return []url.Values{q}, false, nil
}

// fromMatomo maps one Matomo tracking request onto an adnek event. A non-empty reason means the request is
// dropped on purpose (bot, unsupported); err means it is invalid. Overrides that need token_auth in
// Matomo (cip, cid, geo) are ignored: a public endpoint never takes them from the client. cdt counts within the last 24 h
// (matomo_apps.go), where Matomo needs no token either. uid is kept only with
// consent and pseudonymised (tracking.go).
func fromMatomo(r *http.Request, q url.Values) (payload, string, error) {
	if q.Get("rec") != "1" {
		return payload{}, "", errors.New("rec=1 is required")
	}
	site, err := strconv.ParseUint(q.Get("idsite"), 10, 32)
	if err != nil || site == 0 {
		return payload{}, "", errors.New("idsite must be an adnek site id")
	}
	ua := q.Get("ua") // Matomo allows ua and lang overrides without a token; they only replace headers
	if isBot(cmp.Or(ua, r.UserAgent())) {
		return payload{}, "bot", nil
	}
	p := payload{
		WireEvent: event.WireEvent{
			Site: uint32(site), Type: event.TypePageview, URL: q.Get("url"), Ref: q.Get("urlref"),
			Title:   truncate(q.Get("action_name"), maxTitle),
			Lang:    truncate(cmp.Or(q.Get("lang"), firstLanguage(r.Header.Get("Accept-Language"))), maxLang),
			Consent: q.Get("consent") == "1",
			Props:   map[string]string{},
			TS:      matomoTime(q.Get("cdt")), // queued requests of the mobile SDKs (matomo_apps.go)
		},
		ua: ua,
		// matomo.js resends the stored attribution campaign on every hit; enrich uses it only when the
		// page URL carries no campaign parameter (internal/enrich/campaign.go).
		rcn: truncate(q.Get("_rcn"), maxPropValue), rck: truncate(q.Get("_rck"), maxPropValue),
	}
	if s := q.Get("res"); screenRe.MatchString(s) {
		p.Screen = s
	}
	if p.Consent { // same rule as /api/event: the tracker's id only with consent, else the cookieless hash
		p.VID = strings.ToLower(q.Get("_id"))
	}
	prop := func(k, v string) {
		if v != "" && len(p.Props) < maxProps {
			p.Props[k] = truncate(v, maxPropValue)
		}
	}

	if p.Consent { // pseudonymised by the collector for sites that keep user ids (tracking.go)
		p.UID = q.Get("uid")
	}
	p.UAData = uaData(q.Get("uadata")) // matomo.js sends the high-entropy Client Hints (hints.go)
	if q.Get("ping") == "1" {
		// Heartbeat (enableHeartBeatTimer): it carries no time on page, but as a passive page_engagement it extends
		// the visit's end without counting as an action, like the adnek tracker's heartbeat.
		p.Type, p.Title, p.Props = event.TypeEngagement, "", nil
		return p, "", nil
	}
	switch {
	case matomoContent(q, &p, prop): // content tracking (c_n, c_p, c_t, c_i)
	case q.Has("e_c") || q.Has("e_a"):
		cat, act := q.Get("e_c"), q.Get("e_a")
		if cat == "" || act == "" {
			return payload{}, "", errors.New("events need e_c and e_a")
		}
		p.Type, p.Name, p.Value = event.TypeEvent, truncate(cat+"/"+act, maxName), number(q.Get("e_v"))
		prop("category", cat)
		prop("action", act)
		prop("name", q.Get("e_n"))
	case q.Has("link"):
		p.Type, p.Name = event.TypeOutlink, q.Get("link")
	case q.Has("download"):
		p.Type, p.Name = event.TypeDownload, q.Get("download")
	case q.Get("idgoal") == "0": // ecommerce order or cart update (matomo_ecommerce.go)
		matomoCart(q, &p)
	case q.Has("idgoal"):
		id, err := strconv.ParseUint(q.Get("idgoal"), 10, 32)
		if err != nil {
			return payload{}, "", errors.New("idgoal must be a goal id")
		}
		p.Type, p.Name, p.Value = event.TypeEvent, "goal:"+strconv.FormatUint(id, 10), number(q.Get("revenue"))
		prop("goal_id", strconv.FormatUint(id, 10))
	case q.Has("search"):
		prop("search", q.Get("search")) // site search stays a pageview (it replaces trackPageView there)
		prop("search_cat", q.Get("search_cat"))
		prop("search_count", q.Get("search_count"))
	case q.Get("ca") == "1":
		return payload{}, "unsupported", nil // other custom actions (plugins such as media or form analytics)
	case strings.HasPrefix(p.Title, "404/"):
		// Matomo's documented 404 convention (setDocumentTitle('404/URL = …/From = …')): the same
		// status=404 pageview the adnek tracker sends for adnek('notfound') / data-404.
		prop(event.PropStatus, "404")
	}
	if p.Type == event.TypePageview {
		matomoProductView(q, &p)
	}
	for _, k := range slices.Sorted(maps.Keys(q)) {
		if n, ok := strings.CutPrefix(k, "dimension"); ok && n != "" && strings.Trim(n, "0123456789") == "" {
			prop(k, q.Get(k))
		}
	}
	if len(p.Props) == 0 {
		p.Props = nil
	}
	return p, "", nil
}

// firstLanguage returns the first tag of an Accept-Language header ("de-DE,de;q=0.9" → "de-DE").
func firstLanguage(h string) string {
	tag, _, _ := strings.Cut(h, ",")
	tag, _, _ = strings.Cut(tag, ";")
	return strings.TrimSpace(tag)
}

// number parses a Matomo numeric value; anything else (incl. NaN and Inf) is 0.
func number(s string) float64 {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// truncate cuts s to at most n runes (Matomo truncates long values instead of rejecting the hit).
func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
