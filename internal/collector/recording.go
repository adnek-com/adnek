package collector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Session recordings (docs/tracking/recordings.md): adnek-rec.js posts gzip-compressed rrweb events to
// POST /api/rec. The body is one line of JSON (recMeta), a newline, then the bytes of one part of the gzip stream.
// Uploads are only taken from consented visitors (a consent id in vid) of websites that record (sites.Site.Records).
const (
	srcRecording = "recording"
	// maxRecSeq bounds the uploads of one recording (the recorder uploads every few seconds while something happens
	// and stops at its own cap first); the worker's byte caps bound the size (recordings.Writer).
	maxRecSeq   = 3000
	maxRecParts = 64
)

var recIDRe = regexp.MustCompile(`^[0-9a-f]{16,32}$`)

// recNamespace keys recording ids (uuid v8 from the visitor and the recorder's id).
var recNamespace = uuid.MustParse("6a1d3f0e-5b8c-4e7a-9d2f-1c0b7a6e5d43")

// recMeta is the JSON line before the data.
type recMeta struct {
	Site  uint32 `json:"site"`
	ID    string `json:"id"`  // the recorder's id of the recording (random, per tab session)
	VID   string `json:"vid"` // the consent id (16 hex); without it nothing is recorded
	Seq   int    `json:"seq"`
	Part  int    `json:"part"`
	Parts int    `json:"parts"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
	URL   string `json:"url"`
}

// handleRecording answers 202 for an accepted (or, like events, a silently excluded) upload, 403 when the site does
// not take recordings from this visitor (the recorder stops), 400/413 for bad uploads.
func (c *Collector) handleRecording(w http.ResponseWriter, r *http.Request) {
	setCORS(w.Header())
	if reason := earlyDrop(r, true); reason != "" { // optout.go
		drop(srcRecording, dropMetric(reason), 1)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	body, ok := readBody(w, r, srcRecording)
	if !ok {
		return
	}
	line, data, _ := bytes.Cut(body, []byte{'\n'})
	var m recMeta
	if err := json.Unmarshal(line, &m); err != nil {
		eventsTotal.WithLabelValues(srcRecording, "invalid").Inc()
		problem(w, http.StatusBadRequest, "Invalid payload", "malformed metadata line")
		return
	}
	site, known := c.o.Sites.Lookup(r.Context(), m.Site)
	if !known && c.trashed(m.Site) { // dropped like its events, so a restored site's recorder was never stopped
		drop(srcRecording, "site_deleted", 1)
		recordDrop(w, r, m.Site, "site_deleted", 1)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	if known {
		recCORS(w, r, site)
	}
	if !known || !site.Records() || !vidRe.MatchString(m.VID) {
		drop(srcRecording, "consent", 1)
		problem(w, http.StatusForbidden, "Not recorded", "this site does not record this visitor")
		return
	}
	if k := r.URL.Query().Get("key"); k != "" {
		if sk, ok := c.siteKey(r.Context(), k); !ok || sk.SiteID != site.ID {
			eventsTotal.WithLabelValues(srcRecording, "invalid").Inc()
			problem(w, http.StatusBadRequest, "Invalid payload", "unknown, revoked or foreign key")
			return
		}
	}
	if err := validRecording(site, m, data); err != nil {
		eventsTotal.WithLabelValues(srcRecording, "invalid").Inc()
		problem(w, http.StatusBadRequest, "Invalid payload", err.Error())
		return
	}
	ip := clientIP(r, c.o.TrustedProxies)
	now := c.o.Now().UTC()
	if !c.rate.take(clientKey(ip), 1, now) || !c.recIP.take(clientKey(ip), len(data), now) {
		drop(srcRecording, "rate", 1)
		w.Header().Set("Retry-After", "1")
		problem(w, http.StatusTooManyRequests, "Too many events", "rate limit per client address exceeded")
		return
	}
	priv := site.PrivacySettings()
	dnt := r.Header.Get("DNT") == "1" || r.Header.Get("Sec-GPC") == "1"
	reason := excluded(priv, ip, r.UserAgent(), dnt)
	switch {
	case !hostAllowed(site, m.URL):
		reason = "host"
	case !viaTrackingHost(site, auth.RequestHost(r, c.o.TrustedProxies)):
		reason = "tracking_host"
	case reason == "":
		reason = c.recKey(r, site)
	}
	if reason != "" {
		drop(srcRecording, reason, 1)
		recordDrop(w, r, m.Site, reason, 1)
		w.WriteHeader(http.StatusAccepted)
		return
	}
	vid, _ := strconv.ParseUint(m.VID, 16, 64)
	id := recordingID(m.Site, vid, m.ID)
	raw := event.Raw{
		EventID: uuid.NewHash(sha256.New(), id, binary.BigEndian.AppendUint32(nil, uint32(m.Seq)<<8|uint32(m.Part)), 8), //nolint:gosec // G115: validated ranges
		OrgID:   site.OrgID, SiteID: m.Site, Timestamp: now, Type: event.TypeRecording,
		URL: stripParams(m.URL, priv), VisitorID: vid, Consent: true,
		Recording: &event.RecordingChunk{ID: id, Seq: uint16(m.Seq), Part: uint8(m.Part), Parts: uint8(m.Parts), //nolint:gosec // G115: validated ranges
			Start: m.Start, End: m.End, Data: data},
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), publishTimeout)
	defer cancel()
	if err := c.o.Publisher.Publish(pctx, raw); err != nil {
		c.o.Log.Error("publish recording failed", "site", m.Site, "err", err)
		problem(w, http.StatusServiceUnavailable, "Service unavailable", "try again later")
		return
	}
	eventsTotal.WithLabelValues(srcRecording, "accepted").Inc()
	w.WriteHeader(http.StatusAccepted)
}

// recKey applies the site's key rule (docs/tracking/server-side.md) to an upload: the snippet's publishable key
// arrives as ?key= of data-api, which the recorder keeps; it must allow the page's origin. Without a key the upload
// needs "accept events without a key" (reason no_key). The key itself was checked before (400 when invalid).
func (c *Collector) recKey(r *http.Request, site sites.Site) string {
	k := r.URL.Query().Get("key")
	if k == "" {
		if site.PrivacySettings().AcceptWithoutKey {
			return ""
		}
		return "no_key"
	}
	sk, _ := c.siteKey(r.Context(), k)
	if !sk.AllowsOrigin(r.Header.Get("Origin")) {
		return "key_origin"
	}
	c.markUsed(payload{key: &sk})
	return ""
}

// recCORS lets the recorder read the answer of its credentialed upload (credentials: the tracking host's opt-out
// cookie, which optedOut checks): the page's origin with credentials instead of "*", only when the origin is one of
// the site's hosts. The recorder stops on any answer but 202, so it must be able to read a 403.
func recCORS(w http.ResponseWriter, r *http.Request, site sites.Site) {
	w.Header().Add("Vary", "Origin")
	if o := r.Header.Get("Origin"); (strings.HasPrefix(o, "https://") || strings.HasPrefix(o, "http://")) && hostAllowed(site, o) {
		w.Header().Set("Access-Control-Allow-Origin", o)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
	}
}

// recPreflight answers a preflight of /api/rec (the recorder's uploads are simple requests and need none; a proxy
// or extension may still send one): the origin with credentials, like recCORS. The upload's own answer decides
// whether the page may read it.
func recPreflight(w http.ResponseWriter, r *http.Request) {
	setCORS(w.Header())
	optOutCORS(w, r)
	w.WriteHeader(http.StatusNoContent)
}

// validRecording checks an upload's metadata and data (the data is checked for the gzip header only: a part of a
// split upload cannot be decompressed alone; the player skips uploads that do not decompress).
func validRecording(site sites.Site, m recMeta, data []byte) error {
	switch {
	case !recIDRe.MatchString(m.ID):
		return errors.New("id must be 16-32 hex characters")
	case m.Seq < 0 || m.Seq > maxRecSeq:
		return fmt.Errorf("seq must be 0-%d", maxRecSeq)
	case m.Parts < 1 || m.Parts > maxRecParts || m.Part < 0 || m.Part >= m.Parts:
		return fmt.Errorf("part must be below parts, parts 1-%d", maxRecParts)
	case m.Start <= 0 || m.End < m.Start:
		return errors.New("start and end must be Unix ms, end >= start")
	case len(data) == 0:
		return errors.New("no data")
	case m.Part == 0 && (len(data) < 2 || data[0] != 0x1f || data[1] != 0x8b):
		return errors.New("data must be gzip")
	}
	return validURL(site, m.URL)
}

// recordingID derives the stored recording id from the visitor and the recorder's id, so an upload can only join a
// recording of the same consented visitor.
func recordingID(siteID uint32, vid uint64, id string) uuid.UUID {
	key := binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint32(nil, siteID), vid)
	return uuid.NewHash(sha256.New(), recNamespace, append(key, id...), 8)
}
