// Package tracker embeds the built browser tracking scripts (served as /adnek.js, /adnek-ext.js, /adnek-hm.js,
// /adnek-rec.js and /adnek-errors.js).
package tracker

import "embed"

//go:embed all:dist
var dist embed.FS

// Script returns the minified tracker dist/adnek.js, or nil if it has not been built
// (run `pnpm --filter @adnek/tracker build` before `go build`).
func Script() []byte {
	b, err := dist.ReadFile("dist/adnek.js")
	if err != nil {
		return nil
	}
	return b
}

// Extension returns the optional extension dist/adnek-ext.js (Web Vitals and content tracking, loaded by adnek.js
// only when the snippet enables them), or nil if it has not been built.
func Extension() []byte {
	b, err := dist.ReadFile("dist/adnek-ext.js")
	if err != nil {
		return nil
	}
	return b
}

// Heatmaps returns the heatmap module dist/adnek-hm.js (capture on sampled page loads, the overlay in the UI; loaded
// by adnek.js only then), or nil if it has not been built.
func Heatmaps() []byte {
	b, err := dist.ReadFile("dist/adnek-hm.js")
	if err != nil {
		return nil
	}
	return b
}

// Recorder returns the session recorder dist/adnek-rec.js (rrweb, loaded by adnek.js only for consented, sampled
// visitors of websites that record; docs/tracking/recordings.md), or nil if it has not been built.
func Recorder() []byte {
	b, err := dist.ReadFile("dist/adnek-rec.js")
	if err != nil {
		return nil
	}
	return b
}

// Errors returns the error capture dist/adnek-errors.js (noise filter, dedupe and cap of uncaught errors and
// adnek('exception'); loaded by adnek.js only for data-errors="true"), or nil if it has not been built.
func Errors() []byte {
	b, err := dist.ReadFile("dist/adnek-errors.js")
	if err != nil {
		return nil
	}
	return b
}
