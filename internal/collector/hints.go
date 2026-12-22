package collector

// User-Agent Client Hints. Like the user agent they only travel to enrich, which
// parses them into device fields; neither is stored nor logged.

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
)

const (
	maxHintBrands = 10
	maxHint       = 64 // bytes per hint value
)

// brandRe matches one entry of a structured brand list header: "Brand";v="124".
var brandRe = regexp.MustCompile(`"([^"]*)"\s*;\s*v\s*=\s*"([^"]*)"`)

// hints merges the high-entropy values a tracker sent (navigator.userAgentData, Matomo's uadata; may be nil) with
// the Sec-CH-UA* headers of the request; the body wins. Oversized values are dropped. It returns nil without hints.
func hints(body *event.Hints, h http.Header) *event.Hints {
	var out event.Hints
	if body != nil {
		out = *body
	}
	if len(out.Brands) == 0 {
		out.Brands = parseBrands(h.Get("Sec-CH-UA"))
	}
	if len(out.FullVersionList) == 0 {
		out.FullVersionList = parseBrands(h.Get("Sec-CH-UA-Full-Version-List"))
	}
	for _, f := range []struct {
		v   *string
		hdr string
	}{{&out.Platform, "Sec-CH-UA-Platform"}, {&out.PlatformVersion, "Sec-CH-UA-Platform-Version"}, {&out.Model, "Sec-CH-UA-Model"}} {
		if *f.v == "" {
			*f.v = unquote(h.Get(f.hdr))
		}
		if len(*f.v) > maxHint {
			*f.v = ""
		}
	}
	out.Brands, out.FullVersionList = boundBrands(out.Brands), boundBrands(out.FullVersionList)
	if len(out.Brands) == 0 && len(out.FullVersionList) == 0 && out.Platform == "" {
		return nil
	}
	return &out
}

// uaData decodes Matomo's uadata parameter (the JSON of userAgentData.getHighEntropyValues); nil if malformed.
func uaData(s string) *event.Hints {
	var h event.Hints
	if s == "" || len(s) > 2048 || json.Unmarshal([]byte(s), &h) != nil {
		return nil
	}
	return &h
}

func parseBrands(v string) []event.Brand {
	var bs []event.Brand
	for _, m := range brandRe.FindAllStringSubmatch(v, maxHintBrands) {
		bs = append(bs, event.Brand{Brand: m[1], Version: m[2]})
	}
	return bs
}

// boundBrands keeps the first maxHintBrands entries and drops entries with oversized values.
func boundBrands(bs []event.Brand) []event.Brand {
	var out []event.Brand
	for _, b := range bs {
		if len(out) < maxHintBrands && len(b.Brand) <= maxHint && len(b.Version) <= maxHint {
			out = append(out, b)
		}
	}
	return out
}

// unquote returns a structured-header string ("Windows") without its quotes.
func unquote(v string) string {
	if s, err := strconv.Unquote(strings.TrimSpace(v)); err == nil {
		return s
	}
	return strings.Trim(strings.TrimSpace(v), `"`)
}

// headerLang gives events without a language (the tracker sends navigator.language only with consent, so it reads
// nothing from the device without it) the first tag of the request's Accept-Language header, which every browser
// sends with every request anyway.
func headerLang(ps []payload, r *http.Request) {
	for i := range ps {
		if ps[i].Lang == "" {
			ps[i].Lang = clip.Runes(firstLanguage(r.Header.Get("Accept-Language")), maxLang)
		}
	}
}
