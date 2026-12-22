// Package storenotify receives the server notifications of the app stores for an app (docs/tracking/mobile-apps.md,
// "Store notifications"): App Store Server Notifications V2 and Google Play real-time developer notifications. It
// verifies them (Apple's certificate chain, Google's OIDC token), maps subscription changes to adnek's subscription
// events and hands those to the collector like events of a backend (Sink). Every app has one endpoint per store,
// addressed by a secret path token; a notification is processed once (its id is remembered for 30 days).
package storenotify

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// Stores.
const (
	Apple  = sites.StoreApple
	Google = sites.StoreGoogle
)

// Path is the prefix of the endpoints: Path + "<store>/<token>".
const Path = "/api/v1/store/"

// Store keeps the endpoints and what was processed (storage/postgres).
type Store interface {
	// StoreEndpoint returns the endpoint of store whose token has the hex SHA-256 hash (system scope);
	// sites.ErrStoreEndpointNotFound if none.
	StoreEndpoint(ctx context.Context, store, hash string) (sites.StoreEndpoint, error)
	// Remember records key for the site's store and reports whether it is new (false: seen before, a duplicate).
	// Keys of notifications are kept 30 days, trial states (trial) a year.
	RememberStore(ctx context.Context, siteID uint32, store, key string, trial bool) (bool, error)
	// Seen reports whether key is recorded.
	SeenStore(ctx context.Context, siteID uint32, store, key string) (bool, error)
	// Forget removes key and reports whether it was there.
	ForgetStore(ctx context.Context, siteID uint32, store, key string) (bool, error)
	// Received stamps the endpoint's last notification.
	StoreReceived(ctx context.Context, siteID uint32, store string, at time.Time) error
}

// Sink validates and publishes events of a trusted server integration of one site (*collector.Collector). retry: the
// events could not be queued now (the store should send again); other errors mean invalid events.
type Sink interface {
	AcceptServer(r *http.Request, siteID uint32, ws []event.WireEvent) (retry bool, err error)
}

// SiteLookup resolves sites in memory (*sites.Registry).
type SiteLookup interface {
	Lookup(ctx context.Context, id uint32) (sites.Site, bool)
}

// Handler serves the endpoints.
type Handler struct {
	Store Store
	Sink  Sink
	Sites SiteLookup
	// BaseURL (ADNEK_BASE_URL) + the request path is the audience of Google's push tokens.
	BaseURL string
	Log     *slog.Logger

	// Test seams: Apple's trust anchor (nil: Apple Root CA - G3), Google's token keys (nil: Google's JWKS) and the clock.
	AppleRoots *x509.CertPool
	GoogleKeys oidc.KeySet
	Now        func() time.Time
}

// Routes mounts the endpoints.
func (h *Handler) Routes(mux *http.ServeMux) {
	if h.AppleRoots == nil {
		h.AppleRoots = AppleRoots()
	}
	if h.GoogleKeys == nil {
		h.GoogleKeys = googleKeys()
	}
	if h.Now == nil {
		h.Now = time.Now
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	mux.HandleFunc("POST "+Path+"{store}/{token}", h.serve)
}

// maxBody bounds a notification (Apple's are a few KiB, Pub/Sub's smaller).
const maxBody = 64 << 10

// staleAfter keeps a notification's time inside the collector's window (24 h): a retry that comes later is stored at
// the edge of the window instead of being dropped.
const staleAfter = 23 * time.Hour

func (h *Handler) serve(w http.ResponseWriter, r *http.Request) {
	store, token := r.PathValue("store"), r.PathValue("token")
	if store != Apple && store != Google || token == "" {
		http.NotFound(w, r)
		return
	}
	sum := sha256.Sum256([]byte(token))
	// The token decides the org (system scope for the lookup only); everything after it runs in that org.
	ep, err := h.Store.StoreEndpoint(authz.System(r.Context()), store, hex.EncodeToString(sum[:]))
	ctx := authz.WithTenant(r.Context(), ep.OrgID)
	switch {
	case errors.Is(err, sites.ErrStoreEndpointNotFound) || err == nil && !ep.Enabled:
		http.NotFound(w, r) // unknown and turned-off endpoints look the same
		return
	case err != nil:
		h.fail(w, "store endpoint", err)
		return
	}
	site, ok := h.Sites.Lookup(ctx, ep.SiteID)
	if !ok || site.Kind != sites.KindApp {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "body too large or unreadable", http.StatusBadRequest)
		return
	}
	now := h.Now()
	var n *notification
	if store == Apple {
		n, err = h.apple(body, now)
	} else {
		n, err = h.google(ctx, r, ep, body, now)
	}
	switch {
	case errors.Is(err, errSignature):
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !site.PrivacySettings().AllowsHost(site.Domain, strings.ToLower(n.app)) {
		http.Error(w, "the notification is for another app ("+n.app+")", http.StatusBadRequest)
		return
	}
	if err := h.Store.StoreReceived(ctx, ep.SiteID, store, now); err != nil {
		h.Log.Warn("store notification: stamp", "site", ep.SiteID, "err", err)
	}
	if n.skip { // sandbox or test: received, nothing to count
		w.WriteHeader(http.StatusOK)
		return
	}
	first, err := h.Store.RememberStore(ctx, ep.SiteID, store, n.id, false)
	if err != nil {
		h.fail(w, "store notification: remember", err)
		return
	}
	if !first { // a retry of a notification that was processed
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := h.process(ctx, w, r, ep, store, n, now); err != nil {
		if _, ferr := h.Store.ForgetStore(ctx, ep.SiteID, store, n.id); ferr != nil { // let the store's retry try again
			h.Log.Error("store notification: forget", "site", ep.SiteID, "err", ferr)
		}
		return // process answered
	}
	w.WriteHeader(http.StatusOK)
}

// notification is a verified store notification, mapped.
type notification struct {
	id, app string // the notification's id; the bundle id or package name
	skip    bool   // sandbox or test notification: nothing to count
	name    string // the subscription event; "" none
	at      time.Time
	props   map[string]string
	uid     string
	// Apple's trial state of the original transaction: key, whether this notification starts or ends a trial.
	trialKey             string
	startTrial, endTrial bool
	trialDependent       bool // the event name depends on the trial state (resolved in process)
	apple                *appleNotification
	tx                   *appleTransaction
}

func (h *Handler) apple(body []byte, now time.Time) (*notification, error) {
	an, tx, err := decodeApple(body, h.AppleRoots, now)
	if err != nil {
		return nil, err
	}
	n := &notification{id: an.NotificationUUID, app: an.Data.BundleID, at: time.UnixMilli(an.SignedDate), apple: an, tx: tx,
		skip: an.NotificationType == "TEST" || an.Data.Environment != "Production"}
	if n.id == "" {
		return nil, errors.New("notification without notificationUUID")
	}
	if tx != nil && tx.Type == appleSubscription {
		n.trialKey, n.trialDependent = "trial:"+tx.OriginalTransactionID, true
		n.uid = tx.AppAccountToken
	}
	return n, nil
}

func (h *Handler) google(ctx context.Context, r *http.Request, ep sites.StoreEndpoint, body []byte, now time.Time) (*notification, error) {
	aud := strings.TrimRight(h.BaseURL, "/") + r.URL.Path
	if err := verifyGoogle(ctx, h.GoogleKeys, r.Header.Get("Authorization"), aud, ep.ServiceAccount, now); err != nil {
		return nil, err
	}
	id, gn, err := decodeGoogle(body)
	if err != nil {
		return nil, err
	}
	n := &notification{id: id, app: gn.PackageName, at: gn.eventTime(), skip: gn.Test != nil, name: mapGoogle(gn)}
	if gn.Subscription != nil && gn.Subscription.SubscriptionID != "" {
		n.props = map[string]string{event.PropPlan: clip.Runes(gn.Subscription.SubscriptionID, 256)}
	}
	return n, nil
}

// process resolves the trial state, sends the event (if any) and keeps the trial state. On error it has answered.
func (h *Handler) process(ctx context.Context, w http.ResponseWriter, r *http.Request, ep sites.StoreEndpoint, store string, n *notification, now time.Time) error {
	if n.trialDependent {
		inTrial, err := h.Store.SeenStore(ctx, ep.SiteID, store, n.trialKey)
		if err != nil {
			h.fail(w, "store notification: trial state", err)
			return err
		}
		n.name, n.startTrial, n.endTrial = mapApple(n.apple, n.tx, inTrial)
		if n.name != "" {
			n.props = appleProps(n.name, n.tx)
		}
	}
	if n.name != "" {
		if retry, err := h.Sink.AcceptServer(r, ep.SiteID, []event.WireEvent{h.wire(ep.SiteID, store, n, now)}); err != nil {
			status := http.StatusBadRequest
			if retry {
				status = http.StatusServiceUnavailable
			}
			h.Log.Warn("store notification: event refused", "site", ep.SiteID, "store", store, "event", n.name, "err", err)
			http.Error(w, err.Error(), status)
			return err
		}
	}
	switch {
	case n.startTrial:
		if _, err := h.Store.RememberStore(ctx, ep.SiteID, store, n.trialKey, true); err != nil {
			h.Log.Error("store notification: keep trial", "site", ep.SiteID, "err", err) // the event is sent: answer 200
		}
	case n.endTrial:
		if _, err := h.Store.ForgetStore(ctx, ep.SiteID, store, n.trialKey); err != nil {
			h.Log.Error("store notification: end trial", "site", ep.SiteID, "err", err)
		}
	}
	return nil
}

// eventSpace namespaces the event ids of store notifications (a fixed random UUID).
var eventSpace = uuid.MustParse("6f1d7c2a-93b4-4c58-8e0a-2b7d5f9c1e34")

// wire is the subscription event of n: a custom event at the notification's time (kept within the collector's
// window), with the subscriber's app account token as user id (sent with consent, see the docs) and an event id derived
// from the notification, so the collector stores a resent notification once.
func (h *Handler) wire(siteID uint32, store string, n *notification, now time.Time) event.WireEvent {
	at := n.at
	if at.IsZero() || at.After(now) || now.Sub(at) > staleAfter {
		at = now
	}
	eid := uuid.NewSHA1(eventSpace, []byte(n.id))
	eid[6] = eid[6]&0x0f | 0x40 // the collector takes UUID v4 ids only
	w := event.WireEvent{Site: siteID, Type: event.TypeEvent, Name: n.name, URL: "app://" + strings.ToLower(n.app) + "/",
		Props: n.props, TS: at.UnixMilli(), EID: eid.String(), SDK: map[string]string{Apple: "app-store/1", Google: "google-play/1"}[store]}
	if n.uid != "" {
		w.UID, w.Consent = n.uid, true
	}
	return w
}

func (h *Handler) fail(w http.ResponseWriter, what string, err error) {
	h.Log.Error(what, "err", err)
	http.Error(w, "try again later", http.StatusServiceUnavailable)
}
