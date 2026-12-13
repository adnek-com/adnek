package enrich

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// GroupingV2 is the props grouping value of exceptions fingerprinted by the per-format parser (event.PropGrouping).
const GroupingV2 = "2"

// Stack formats the per-format parser knows (adnek-internal design/errors.md §6.1).
const (
	fmtUnknown = iota
	fmtV8      // Chrome, Edge, Node, Deno: "    at fn (file:line:col)"
	fmtGecko   // Firefox, Safari: "fn@file:line:col"
	fmtPython  // "  File "x", line n, in fn", most recent call last
	fmtGo      // "goroutine 1 [running]:", "pkg.fn(...)", "\t/path/file.go:n +0x.."
	fmtPHP     // "#0 /path(n): fn()"
	fmtJVM     // "\tat pkg.Class.method(File.java:n)"
	fmtDotNet  // "   at Ns.Class.Method() in file:line n"
)

// maxLine is how much of a stack line is matched (longer lines are cut first).
const maxLine = 1024

var (
	v8Frame   = regexp.MustCompile(`^\s*at (?:(.+?) \()?(.+?)(?::(\d+))?(?::(\d+))?\)?$`)
	v8Eval    = regexp.MustCompile(`\(([^()\s]+?):(\d+):(\d+)\)`)
	geckoLine = regexp.MustCompile(`^[^@]*@\S+:\d+(?::\d+)?$`)
	geckoPos  = regexp.MustCompile(`(?::\d+){1,2}$`)
	geckoEval = regexp.MustCompile(`^(\S+) line (\d+) >`)
	goHeader  = regexp.MustCompile(`^goroutine (\d+) \[([^\]]*)\]:$`)
	goFunc    = regexp.MustCompile(`^(\S.*)\((.*)\)$`)
	goFile    = regexp.MustCompile(`^\t(.+):(\d+)(?: \+0x[0-9a-f]+)?$`)
	pyFrame   = regexp.MustCompile(`^\s*File "(.+)", line (\d+), in (.+)$`)
	pyChain   = regexp.MustCompile(`^(During handling of the above exception, another exception occurred|The above exception was the direct cause of the following exception):$`)
	phpFrame  = regexp.MustCompile(`^#(\d+) (?:(.+)\((\d+)\)|\[internal function\]): (.+?)\(.*\)$`)
	jvmFrame  = regexp.MustCompile(`^\s*at (?:\S*/)?([^\s(]+)\.([^\s.(]+)\(([^)]*)\)(?: ~?\[[^\]]*\])?$`)
	jvmCause  = regexp.MustCompile(`^\s*(?:Caused by|Suppressed): ([\w$.]+)(?:: (.*))?$`)
	jvmSource = regexp.MustCompile(`^(?:Native Method|Unknown Source(?::\d+)?|[^\s:]+(?::\d+)?)$`)
	// netFrame also reads the German .NET Framework ("bei … in …:Zeile n").
	netFrame = regexp.MustCompile(`^\s*(?:at|bei) ([^\s(]+)\(([^)]*)\)(?: in (.+):(?:line|Zeile) (\d+)\.?)?$`)
	nativeAt = regexp.MustCompile(`^\s*at \d+\s`) // Kotlin/Native "at 0   app.kexe   0x…": not V8
)

// frame is one parsed stack frame: its normalised path and function, and how much it belongs to the application.
type frame struct {
	path, fn string
	class    int // inApp, library or runtime
}

const (
	inApp = iota
	library
	runtime
)

// GroupException returns an exception's fingerprint (16 hex characters) and grouping version: GroupingV2 when the
// per-format parser grouped it (design §6.1), "" when the stack's format is unknown and ExceptionFingerprint did, so
// Dart, Apple, Kotlin/Native, C++ and Rust traces keep their groups byte for byte.
//
// v2 rules: network errors group per type and chunk-load errors into one group; otherwise the first five in-app frames
// (path|function, never line or column) identify the group, minified code groups coarsely by type, message and the
// top frame's file, and an exception without a usable stack groups by type and normalised message.
func GroupException(typ, message, stack string) (fingerprint, grouping string) {
	typ = strings.TrimSpace(typ)
	lines := strings.Split(stack, "\n")
	for i, l := range lines {
		if len(l) > maxLine {
			l = l[:maxLine]
		}
		lines[i] = strings.TrimRight(l, "\r ")
	}
	format := detect(lines)
	if format == fmtUnknown && strings.TrimSpace(stack) != "" {
		return ExceptionFingerprint(typ, stack), ""
	}
	switch {
	case chunkLoad(typ, message):
		return hash("chunk-load"), GroupingV2
	case networkError(typ, message):
		return hash(typ, "network-error"), GroupingV2
	}
	frames, causes := parse(format, lines)
	if len(frames) == 0 {
		return hash(typ, "message", NormalizeMessage(message)), GroupingV2
	}
	top := frames[0]
	if (format == fmtV8 || format == fmtGecko) && (minifiedFn.MatchString(top.fn) || strings.Contains(path.Base(top.path), ".min.")) {
		return hash(typ, "minified", NormalizeMessage(message), path.Base(top.path)), GroupingV2
	}
	parts := append([]string{typ}, causes...)
	for _, f := range frames {
		parts = append(parts, f.path+"|"+f.fn)
	}
	return hash(parts...), GroupingV2
}

var minifiedFn = regexp.MustCompile(`^[A-Za-z_$][\w$]?$`)

// hash is the first 16 hex characters of SHA-256 over "2" and parts, one per line.
func hash(parts ...string) string {
	h := sha256.New()
	h.Write([]byte(GroupingV2))
	for _, p := range parts {
		h.Write([]byte{'\n'})
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// detect returns the format of the first line that is a frame of a known format; a frame line of another format
// (frameRe: #0 …, 0 …, 0: …) means unknown.
func detect(lines []string) int {
	for _, l := range lines {
		switch {
		case goHeader.MatchString(l):
			return fmtGo
		case pyFrame.MatchString(l):
			return fmtPython
		case phpFrame.MatchString(l):
			return fmtPHP
		case netFrame.MatchString(l):
			if m := netFrame.FindStringSubmatch(l); m[3] == "" && m[2] != "" && jvmSource.MatchString(m[2]) && jvmFrame.MatchString(l) {
				return fmtJVM
			}
			return fmtDotNet
		case jvmFrame.MatchString(l): // with a ~[jar] suffix
			return fmtJVM
		case nativeAt.MatchString(l):
			return fmtUnknown
		case strings.HasPrefix(strings.TrimLeft(l, " \t"), "at ") && v8Frame.MatchString(l):
			return fmtV8
		case geckoLine.MatchString(strings.TrimSpace(l)):
			return fmtGecko
		case frameRe.MatchString(l):
			return fmtUnknown
		}
	}
	return fmtUnknown
}

// parse returns the frames of the stack's top (outermost) exception, at most five in-app frames (or, without any, the
// first five that are not runtime), and for JVM traces the types of its causes.
func parse(format int, lines []string) ([]frame, []string) {
	var fs []frame
	var causes []string
	switch format {
	case fmtV8:
		fs = parseV8(lines)
	case fmtGecko:
		fs = parseGecko(lines)
	case fmtPython:
		fs = parsePython(lines)
	case fmtGo:
		fs = parseGo(lines)
	case fmtPHP:
		fs = parsePHP(lines)
	case fmtJVM:
		fs, causes = parseJVM(lines)
	case fmtDotNet:
		fs = parseDotNet(lines)
	}
	return pick(fs), causes
}

// pick keeps the first fingerprintFrames in-app frames, consecutive duplicates (recursion) collapsed; without any
// in-app frame it takes the first ones that are not runtime.
func pick(fs []frame) []frame {
	for _, maxClass := range []int{inApp, library} {
		var out []frame
		for _, f := range fs {
			if f.class > maxClass || len(out) > 0 && out[len(out)-1].path == f.path && out[len(out)-1].fn == f.fn {
				continue
			}
			if out = append(out, f); len(out) == fingerprintFrames {
				break
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// causedBy reports whether a line starts the frames of a cause (the tracker appends "Caused by: Name: message").
func causedBy(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "Caused by:") }

func parseV8(lines []string) []frame {
	var fs []frame
	for _, l := range lines {
		if causedBy(l) && len(fs) > 0 {
			break
		}
		if !strings.HasPrefix(strings.TrimLeft(l, " \t"), "at ") {
			continue // header and message lines
		}
		m := v8Frame.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		fn, file := m[1], m[2]
		if fn == "" {
			file = strings.TrimPrefix(file, "async ")
		}
		if strings.Contains(l, "(eval at ") {
			if e := v8Eval.FindStringSubmatch(l); e != nil {
				file = e[1]
			}
			if i := strings.Index(fn, " (eval at "); i >= 0 {
				fn = fn[:i]
			}
		}
		fs = append(fs, jsFrame(fn, file))
	}
	return fs
}

func parseGecko(lines []string) []frame {
	var fs []frame
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if causedBy(l) && len(fs) > 0 {
			break
		}
		fn, file, ok := strings.Cut(l, "@") // the first @: node_modules/@scope/ holds another
		switch {
		case !ok && l == "[native code]":
			fs = append(fs, frame{class: runtime})
			continue
		case !ok:
			continue
		}
		file = geckoPos.ReplaceAllString(file, "")
		if m := geckoEval.FindStringSubmatch(file); m != nil {
			file = m[1]
		}
		fs = append(fs, jsFrame(fn, file))
	}
	return fs
}

// parsePython reads the last chained block (the exception that was raised last), most recent call first.
func parsePython(lines []string) []frame {
	start := 0
	for i, l := range lines {
		if pyChain.MatchString(strings.TrimSpace(l)) {
			start = i + 1
		}
	}
	var fs []frame
	for _, l := range lines[start:] {
		m := pyFrame.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		p := slashes(m[1])
		class := inApp
		switch {
		case strings.HasPrefix(p, "<frozen"):
			class = runtime
		case strings.Contains(p, "/site-packages/") || strings.Contains(p, "/dist-packages/") || pyStdlib.MatchString(p):
			class = library
		}
		fs = append(fs, frame{path: path.Base(p), fn: strings.TrimSpace(m[3]), class: class})
	}
	slices.Reverse(fs)
	return fs
}

var pyStdlib = regexp.MustCompile(`(?i)/lib/python\d+(?:\.\d+)?/|/python\d+/lib/`)

// parseGo reads the first goroutine block: pairs of a function line and its file line.
func parseGo(lines []string) []frame {
	var fs []frame
	in, fn := false, ""
	for _, l := range lines {
		if goHeader.MatchString(l) {
			if in {
				break
			}
			in = true
			continue
		}
		if !in {
			continue
		}
		if m := goFile.FindStringSubmatch(l); m != nil && fn != "" {
			fs = append(fs, goFrame(fn, slashes(m[1])))
			fn = ""
			continue
		}
		if m := goFunc.FindStringSubmatch(l); m != nil && !strings.HasPrefix(l, "created by ") {
			fn = m[1]
		}
	}
	return fs
}

var (
	goClosure  = regexp.MustCompile(`\.func\d+(?:\.\d+)*$`)
	goGenerics = regexp.MustCompile(`\[[^\]]*\]`)
)

func goFrame(fn, file string) frame {
	fn = goClosure.ReplaceAllString(goGenerics.ReplaceAllString(fn, ""), ".func")
	f := frame{path: path.Base(file), fn: fn}
	pkg := fn
	if i := strings.LastIndex(pkg, "/"); i >= 0 {
		pkg = pkg[:i]
	} else if i := strings.Index(pkg, "."); i >= 0 {
		pkg = pkg[:i]
	}
	root, _, _ := strings.Cut(pkg, "/")
	switch {
	case fn == "panic" || strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "runtime/debug.") || strings.HasPrefix(fn, "panic("):
		f.class = runtime
	case strings.Contains(file, "/go/pkg/mod/") || strings.Contains(file, "/usr/local/go/src/") || strings.Contains(file, "/usr/lib/go/src/") ||
		strings.Contains(file, "/Program Files/Go/src/") || strings.HasPrefix(fn, "github.com/adnek-com/adnek-go") ||
		root != "main" && !strings.Contains(root, "."): // the standard library: no domain in the import path
		f.class = library
	}
	return f
}

func parsePHP(lines []string) []frame {
	var fs []frame
	for _, l := range lines {
		m := phpFrame.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		fn := phpClosure.ReplaceAllString(m[4], "{closure}")
		if m[2] == "" { // [internal function]
			fs = append(fs, frame{fn: fn, class: runtime})
			continue
		}
		p := slashes(m[2])
		class := inApp
		if strings.Contains(p, "/vendor/") {
			class = library
		}
		fs = append(fs, frame{path: path.Base(p), fn: fn, class: class})
	}
	return fs
}

var phpClosure = regexp.MustCompile(`\{closure:[^}]*\}`)

// parseJVM reads the outermost exception's frames and the types of its "Caused by:" exceptions.
func parseJVM(lines []string) ([]frame, []string) {
	var fs []frame
	var causes []string
	outer := true
	for _, l := range lines {
		if m := jvmCause.FindStringSubmatch(l); m != nil {
			if strings.HasPrefix(strings.TrimSpace(l), "Caused by") {
				causes = append(causes, m[1])
			}
			outer = false
			continue
		}
		m := jvmFrame.FindStringSubmatch(l)
		if m == nil || !outer {
			continue
		}
		fn := jvmName(m[1] + "." + m[2])
		file, _, _ := strings.Cut(m[3], ":")
		if file == "Native Method" || strings.HasPrefix(file, "Unknown Source") {
			file = ""
		}
		class := inApp
		switch {
		case hasAnyPrefix(fn, "java.", "jdk.", "sun."):
			class = runtime
		case hasAnyPrefix(fn, "javax.", "com.sun.", "kotlin.", "kotlinx.", "io.netty.", "jakarta."):
			class = library
		}
		fs = append(fs, frame{path: file, fn: fn, class: class})
	}
	return fs, causes
}

var jvmNames = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`lambda\$([\w$]+?)\$\d+`), "lambda$$$1"},
	{regexp.MustCompile(`\$\$Lambda[^.]*`), "$$$$Lambda"},
	{regexp.MustCompile(`(Generated\w*Accessor)\d+`), "$1"},
	{regexp.MustCompile(`(\$\$(?:EnhancerBySpringCGLIB|EnhancerByCGLIB|FastClassBySpringCGLIB|SpringCGLIB))\$\$\w+`), "$1"},
	{regexp.MustCompile(`(\$HibernateProxy)\$\w+`), "$1"},
}

func jvmName(fn string) string {
	for _, n := range jvmNames {
		fn = n.re.ReplaceAllString(fn, n.repl)
	}
	return fn
}

// parseDotNet reads the outermost exception's frames: those after the last "--- End of inner exception stack trace ---".
func parseDotNet(lines []string) []frame {
	var fs []frame
	for _, l := range lines {
		if strings.Contains(l, "--- End of inner exception stack trace ---") {
			fs = nil
			continue
		}
		m := netFrame.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		fn := m[1]
		for _, n := range netNames {
			fn = n.re.ReplaceAllString(fn, n.repl)
		}
		class := inApp
		if hasAnyPrefix(fn, "System.", "Microsoft.") {
			class = library
		}
		fs = append(fs, frame{path: path.Base(slashes(m[3])), fn: fn, class: class})
	}
	return fs
}

var netNames = []struct {
	re   *regexp.Regexp
	repl string
}{
	{regexp.MustCompile(`<(\w+)>d__\d+\.MoveNext$`), "$1"},
	{regexp.MustCompile(`<>c__DisplayClass[\w]*`), "<>c"},
	{regexp.MustCompile(`(<\w+>b)__\d+(?:_\d+)?`), "$1"},
}

// jsFrame normalises a V8 or Firefox/Safari frame: path without origin, query, fragment, bundler prefixes and
// content hashes; function without async/new prefixes, aliases and receivers.
func jsFrame(fn, file string) frame {
	f := frame{fn: jsFunction(fn)}
	raw := file
	lower := strings.ToLower(raw)
	switch {
	case raw == "" || raw == "native" || raw == "<anonymous>" || strings.HasPrefix(raw, "index ") ||
		strings.HasPrefix(lower, "node:") || strings.HasPrefix(raw, "internal/"):
		f.class = runtime
		if strings.HasPrefix(lower, "node:") || strings.HasPrefix(raw, "internal/") {
			f.path = raw
		}
		return f
	case hasAnyPrefix(lower, "chrome-extension:", "moz-extension:", "safari-extension:", "safari-web-extension:", "webkit-masked-url:"):
		f.class = library
	}
	if i := strings.IndexAny(raw, "?#"); i >= 0 {
		raw = raw[:i]
	}
	host := ""
	if m := originRe.FindStringSubmatch(raw); m != nil {
		host, raw = m[1], raw[len(m[0]):]
	}
	p := slashes(raw)
	for {
		t := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(p, "/@fs/"), "./"), "/")
		if t == p {
			break
		}
		p = t
	}
	f.path = jsPath(p)
	switch {
	case f.class == library:
	case strings.Contains(p, "node_modules/") || hasAnyPrefix(p, "@babel/", "core-js/", "tslib/") ||
		strings.Contains(p, "/@babel/") || strings.Contains(p, "/core-js/") || strings.Contains(p, "/tslib/") ||
		host == "unpkg.com" || host == "cdn.jsdelivr.net" || host == "cdnjs.cloudflare.com" || host == "esm.sh" ||
		slices.Contains([]string{"adnek.js", "adnek-ext.js"}, path.Base(p)) || strings.Contains(p, "@adnek/"):
		f.class = library
	}
	return f
}

var originRe = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://([^/]*)`)

var (
	verSegment = regexp.MustCompile(`^v?\d+(?:\.\d+)+$|^[0-9a-fA-F]{7,}$`)
	allDigits  = regexp.MustCompile(`^\d+$`)
	hexToken   = regexp.MustCompile(`^[0-9a-fA-F]{8,}$`)
	nameToken  = regexp.MustCompile(`[.\-_]?[^.\-_]*`) // a file name token with its leading separator
)

// jsPath replaces version and build-id directories with <v> and removes content hashes from the file name.
func jsPath(p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs[:len(segs)-1] {
		if verSegment.MatchString(s) || len(s) >= 16 && strings.ContainsAny(s, "0123456789") {
			segs[i] = "<v>"
		}
	}
	base := segs[len(segs)-1]
	ext := path.Ext(base)
	var name strings.Builder
	for i, t := range nameToken.FindAllString(strings.TrimSuffix(base, ext), -1) {
		switch {
		case t == "":
		case i == 0 && allDigits.MatchString(t):
			name.WriteString("<n>")
		case i == 0 || !contentHash(t[1:]):
			name.WriteString(t)
		}
	}
	segs[len(segs)-1] = name.String() + ext
	return strings.Join(segs, "/")
}

// contentHash reports whether a file name token (not the first) is a build hash: it has a digit, is 8+ hex, or is
// 8+ letters of mixed case (Vite's base64 hashes such as DiwrgTda).
func contentHash(t string) bool {
	if strings.ContainsAny(t, "0123456789") || hexToken.MatchString(t) {
		return true
	}
	if len(t) < 8 {
		return false
	}
	var up, low bool
	for _, r := range t {
		up, low = up || unicode.IsUpper(r), low || unicode.IsLower(r)
	}
	return up && low
}

var (
	jsAlias   = regexp.MustCompile(` \[as [^\]]*\]$`)
	jsEmptyFn = map[string]bool{"<anonymous>": true, "global code": true, "module code": true, "eval code": true,
		"[native code]": true, "?": true}
)

// jsFunction strips async/new prefixes, [as x] aliases, Firefox async causes and receivers; anonymous names are empty.
func jsFunction(fn string) string {
	fn = strings.TrimSpace(fn)
	if i := strings.LastIndex(fn, "*"); i >= 0 { // async*foo, promise callback*foo
		fn = fn[i+1:]
	}
	fn = jsAlias.ReplaceAllString(fn, "")
	for _, p := range []string{"async ", "new "} {
		fn = strings.TrimPrefix(fn, p)
	}
	if jsEmptyFn[fn] || strings.HasSuffix(fn, "/<") {
		return ""
	}
	if i := strings.LastIndex(fn, "."); i >= 0 {
		fn = fn[i+1:]
	}
	if jsEmptyFn[fn] {
		return ""
	}
	return fn
}

func slashes(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// chunkLoad reports a failed lazy chunk or dynamic import (deploy skew): one group for all of them.
func chunkLoad(typ, msg string) bool {
	return typ == "ChunkLoadError" || chunkMsg.MatchString(msg) ||
		strings.Contains(msg, "Failed to fetch dynamically imported module") ||
		strings.Contains(msg, "error loading dynamically imported module") ||
		strings.Contains(msg, "Importing a module script failed")
}

var chunkMsg = regexp.MustCompile(`^Loading (?:CSS )?chunk \S+ failed`)

// networkError reports a failed fetch or an aborted request: one group per type.
func networkError(typ, msg string) bool {
	return typ == "AbortError" || strings.HasPrefix(msg, "Failed to fetch") ||
		strings.HasPrefix(msg, "NetworkError when attempting to fetch resource") || strings.HasPrefix(msg, "Load failed")
}

// messageRe is the alternation of §6.3: the earliest pattern that matches at a position wins.
var messageRe = regexp.MustCompile(`([A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,})` + // 1 e-mail
	`|([A-Za-z][A-Za-z0-9+.-]*://[^\s'"` + "`" + `]+)` + // 2 URL
	`|([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})` + // 3 UUID
	`|(\b\d{1,3}(?:\.\d{1,3}){3}\b)` + // 4 IPv4
	`|(\b0[xX][0-9a-fA-F]+\b|\b[0-9a-fA-F]{8,}\b)` + // 5 hex (8+ only with a digit, checked below)
	`|(\b\d{4}-\d{2}-\d{2}(?:[T ]\d{2}:\d{2}(?::\d{2}(?:\.\d+)?)?(?:Z|[+-]\d{2}:?\d{2})?)?)` + // 6 ISO date
	`|(\b\d+(?:\.\d+)?\b)` + // 7 number
	`|('[^']*'|"[^"]*"|` + "`[^`]*`" + `)`) // 8 quoted

var identRe = regexp.MustCompile(`^[A-Za-z_$][\w$.]{0,63}$`)

// NormalizeMessage replaces the variable parts of an exception message (e-mail, URL, UUID, IP, hex, dates, numbers,
// quoted strings that are not identifiers) with placeholders, collapses spaces and cuts it to 512 bytes, so the same
// error with other values groups together (design §6.3).
func NormalizeMessage(msg string) string {
	var b strings.Builder
	last := 0
	for _, m := range messageRe.FindAllStringSubmatchIndex(msg, -1) {
		s := msg[m[0]:m[1]]
		rep := s
		switch {
		case m[2] >= 0:
			rep = "<email>"
		case m[4] >= 0:
			rep = "<url>"
		case m[6] >= 0:
			rep = "<uuid>"
		case m[8] >= 0:
			rep = "<ip>"
		case m[10] >= 0:
			if strings.HasPrefix(strings.ToLower(s), "0x") || strings.ContainsAny(s, "0123456789") {
				rep = "<hex>"
			}
		case m[12] >= 0:
			rep = "<date>"
		case m[14] >= 0:
			rep = "<n>"
		case m[16] >= 0 && !identRe.MatchString(s[1:len(s)-1]):
			rep = "<str>"
		}
		b.WriteString(msg[last:m[0]])
		b.WriteString(rep)
		last = m[1]
	}
	b.WriteString(msg[last:])
	out := strings.Join(strings.Fields(b.String()), " ")
	if len(out) > 512 {
		out = out[:512]
	}
	return out
}
