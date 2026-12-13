package enrich

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"strings"

	"github.com/adnek-com/adnek/internal/event"
)

// fingerprintFrames is how many top stack frames identify an exception group.
const fingerprintFrames = 5

var (
	hexAddrRe = regexp.MustCompile(`0[xX][0-9a-fA-F]+`)
	numberRe  = regexp.MustCompile(`[0-9]+`)
)

// applyApp takes the app context of an app event (docs/tracking/mobile-apps.md): version, build and platform, and
// OS, OS version, device model and device type in place of what the user agent said. A native app has no browser:
// the SDK's user agent would parse as one (Android, Mobile Safari UI/WKWebView), so browser stays empty there.
func applyApp(ev *event.Event, a *event.App) {
	if a == nil {
		return
	}
	ev.AppVersion, ev.AppBuild, ev.Platform = a.Version, a.Build, a.Platform
	if a.Platform != "web" {
		ev.Browser, ev.BrowserVersion = "", ""
	}
	if a.OS != "" {
		ev.OS, ev.OSVersion = a.OS, a.OSVersion
	}
	if a.Device != "" {
		ev.DeviceModel = a.Device
	}
	if a.DeviceType != "" {
		ev.DeviceType = a.DeviceType
	}
}

// applyException gives an exception event its group (props fingerprint) and keeps its stack for
// app_exception_stacks.
func applyException(ev *event.Event, stack string) {
	if ev.Type != event.TypeException {
		return
	}
	ev.Props = maps.Clone(ev.Props)
	if ev.Props == nil {
		ev.Props = map[string]string{}
	}
	ev.Props[event.PropFingerprint] = ExceptionFingerprint(ev.Name, stack)
	ev.Stack = stack
}

// ExceptionFingerprint groups exceptions: the first 16 hex characters of SHA-256 over the type and the first five
// non-empty stack frames, with hex addresses and all numbers (line and column positions, frame indices, offsets)
// removed, so the same error at the same place groups across builds, devices and app launches.
func ExceptionFingerprint(typ, stack string) string {
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(typ)))
	n := 0
	for line := range strings.SplitSeq(stack, "\n") {
		frame := numberRe.ReplaceAllString(hexAddrRe.ReplaceAllString(line, ""), "")
		frame = strings.Join(strings.Fields(frame), " ")
		if frame == "" {
			continue
		}
		h.Write([]byte{'\n'})
		h.Write([]byte(frame))
		if n++; n == fingerprintFrames {
			break
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
