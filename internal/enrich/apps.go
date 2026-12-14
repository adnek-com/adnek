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
	frameRe   = regexp.MustCompile(`^\s*(?:#\d+\s|at\s|\d+:?\s)`)
	virtRe    = regexp.MustCompile(`\bvirt +([0-9a-fA-F]+)(.*)`)
)

// applyApp takes the app context of an app event (docs/tracking/mobile-apps.md): version, build and platform, and
// OS, OS version, device model and device type in place of what the user agent said, and the network type. A native app has no browser:
// the SDK's user agent would parse as one (Android, Mobile Safari UI/WKWebView), so browser stays empty there.
func applyApp(ev *event.Event, a *event.App) {
	if a == nil {
		return
	}
	ev.AppVersion, ev.AppBuild, ev.Platform, ev.NetworkType = a.Version, a.Build, a.Platform, a.NetworkType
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

// applyException gives an exception event its group (props fingerprint, and grouping "2" when the per-format parser
// made it; a client-sent grouping is dropped) and keeps its stack for app_exception_stacks.
func applyException(ev *event.Event, stack string) {
	if ev.Type != event.TypeException {
		return
	}
	ev.Props = maps.Clone(ev.Props)
	if ev.Props == nil {
		ev.Props = map[string]string{}
	}
	fp, grouping := GroupException(ev.Name, ev.Props[event.PropMessage], stack)
	ev.Props[event.PropFingerprint] = fp
	delete(ev.Props, event.PropGrouping)
	if grouping != "" {
		ev.Props[event.PropGrouping] = grouping
	}
	ev.Stack = stack
}

// ExceptionFingerprint groups exceptions: the first 16 hex characters of SHA-256 over the type and the first five
// stack frames, with hex addresses and all numbers (line and column positions, frame indices, offsets) removed, so
// the same error at the same place groups across builds, devices and app launches. Frames are the lines that look
// like one (#0 …, at …, 0 … or 0: … of native traces); header lines (the message, Dart's pid:, build_id: and
// isolate_dso_base: of a non-symbolic trace) do not count. A stack without such lines uses its first five non-empty
// lines. A non-symbolic Dart frame (abs <address> virt <offset> <symbol>) counts by its virt offset, which is the same
// in every launch of a build (abs is not): such traces group per build until they are symbolicated.
func ExceptionFingerprint(typ, stack string) string {
	var frames, lines []string
	for line := range strings.SplitSeq(stack, "\n") {
		if len(frames) == fingerprintFrames {
			break
		}
		if m := virtRe.FindStringSubmatch(line); m != nil {
			frames = append(frames, "virt "+strings.TrimLeft(m[1], "0")+" "+normalizeFrame(m[2]))
			continue
		}
		frame := normalizeFrame(line)
		switch {
		case frame == "":
		case frameRe.MatchString(line):
			frames = append(frames, frame)
		case len(lines) < fingerprintFrames:
			lines = append(lines, frame)
		}
	}
	if len(frames) == 0 {
		frames = lines
	}
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(typ)))
	for _, f := range frames {
		h.Write([]byte{'\n'})
		h.Write([]byte(f))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// normalizeFrame drops hex addresses, numbers and repeated blanks from a stack line.
func normalizeFrame(line string) string {
	return strings.Join(strings.Fields(numberRe.ReplaceAllString(hexAddrRe.ReplaceAllString(line, ""), "")), " ")
}
