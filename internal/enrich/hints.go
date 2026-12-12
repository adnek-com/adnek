package enrich

// User-Agent Client Hints. Chromium freezes parts of its user agent (UA reduction):
// Windows 11 says "Windows NT 10.0", every macOS "10_15_7", Android "Android 10; K" without a model, and Brave
// or other Chromium brands look like Chrome. The hints carry the real values; uap-go stays the parser of everything
// else (Firefox and Safari send no hints) and the fallback.

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ua-parser/uap-go/uaparser"

	"github.com/adnek-com/adnek/internal/event"
)

// hintOS maps a Sec-CH-UA-Platform value to uap-go's OS family. A version is taken only when the user agent names
// the same OS, so hints never relabel a device.
var hintOS = map[string]string{"Windows": "Windows", "macOS": "Mac OS X", "Android": "Android", "Chrome OS": "Chrome OS"}

// chromeLike are the uap-go browser families of a user agent that may hide another Chromium brand.
var chromeLike = map[string]bool{"Chrome": true, "Chrome Mobile": true, "Chromium": true}

// grease matches the made-up brands Chromium adds to brand lists ("Not_A Brand", "Not)A;Brand", …).
var grease = regexp.MustCompile(`(?i)^not.a.brand$`)

// brandNames are hint brands named differently by uap-go; other brands keep their hint name (Brave, Opera, …).
var brandNames = map[string]string{"Microsoft Edge": "Edge"}

// applyHints corrects the device fields parsed from the user agent with Client Hints (nil: no change).
func applyHints(ev *event.Event, h *event.Hints) {
	if h == nil {
		return
	}
	if hintOS[h.Platform] == ev.OS && h.PlatformVersion != "" {
		ev.OSVersion = osVersion(h.Platform, h.PlatformVersion, ev.OSVersion)
	}
	if h.Platform == "Android" && ev.OS == "Android" && h.Model != "" {
		ev.DeviceModel = h.Model
	}
	if !chromeLike[ev.Browser] {
		return
	}
	list := h.FullVersionList
	if len(list) == 0 {
		list = h.Brands
	}
	for _, b := range list {
		if b.Brand == "" || b.Brand == "Chromium" || b.Brand == "Google Chrome" || grease.MatchString(b.Brand) {
			continue
		}
		ev.Browser, ev.BrowserVersion = b.Brand, major(b.Version)
		if n, ok := brandNames[b.Brand]; ok {
			ev.Browser = n
		}
		return
	}
}

// osVersion returns the OS version a platform version stands for: on Windows 1-10 is Windows 10 and 13 or more is
// Windows 11 (0.x, Windows 7 to 8.1, keeps the user agent's fallback); elsewhere the version without trailing
// ".0" parts (macOS 15.1.1, Android 14).
func osVersion(platform, v, fallback string) string {
	if platform == "Windows" {
		switch n, _ := strconv.Atoi(major(v)); {
		case n >= 13:
			return "11"
		case n >= 1:
			return "10"
		}
		return fallback
	}
	for strings.HasSuffix(v, ".0") {
		v = strings.TrimSuffix(v, ".0")
	}
	return v
}

func major(v string) string {
	m, _, _ := strings.Cut(v, ".")
	return m
}

// deviceModel is uap-go's device model, without the placeholders of reduced and generic user agents ("K").
func deviceModel(c *uaparser.Client) string {
	if strings.HasPrefix(c.Device.Brand, "Generic") || c.Device.Family == "Other" || c.Device.Family == "Spider" {
		return ""
	}
	return c.Device.Model
}
