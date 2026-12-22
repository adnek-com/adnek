package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

// Resource subscriptions (concept §7, P4; MCP 2026-07-28 subscriptions/listen). A client opens one long-lived POST
// whose response stream stays open and names the resource URIs it wants notifications/resources/updated for. Each URI
// is authorized exactly like a resources/read of it (resource.go authorizeResource, plus the exact site) and audited
// (mcp.tool_called, details.subscribe). The SDK (go-sdk v1.9.1, stateless) keeps the stream open, sends the
// acknowledgment and SSE keep-alive comments every 30 s; this file decides what changed:
//
//   - configuration and settings changes: every audited change of an org's or site's state (ChangesState) travels from
//     the replica that made it to every replica over NATS (Options.Changes, queue.StateChanges, adnek.state.<org>.<site>);
//   - tracking health: each stream checks its sites' health (status receiving/quiet/no_data, events dropped in the last
//     hour) once a minute, so health notifications come at most once a minute per resource.
//
// Notifications of one stream are sent at most every notifyDelay, several changes of a resource as one. Every minute
// the stream checks its credential again (revoked, expired, suspended, MCP turned off, a URI no longer readable) and
// ends when it fails (one mcp.tool_called entry per URI, denied with details.ended); after listenIdle without a
// notification it ends too. Both end it gracefully (the listen's result), the client opens a new one. A credential
// holds at most maxSubscriptions URIs (a stream without any counts as one) per process, across /mcp, /mcp/readonly
// and stdio (processListens).

// ChangeFeed carries the state changes of every replica (internal/queue StateChanges).
type ChangeFeed interface {
	Subscribe(fn func(orgID, siteID uint32, action string)) (stop func(), err error)
}

// listenVersion is the first protocol version with subscriptions/listen.
const listenVersion = "2026-07-28"

// Variables for the tests.
var (
	// maxSubscriptions is per credential and process. ponytail: per process, Valkey for a cluster-wide count.
	maxSubscriptions = 20
	listenCheck      = time.Minute      // re-authorization and health checks
	listenIdle       = 30 * time.Minute // a stream without a notification for this long ends
	notifyDelay      = 2 * time.Second  // changes of a stream are sent together after this delay
)

// stateActions are the audit action prefixes that change what a state resource shows (sites and their settings,
// keys, privacy and tracking, configuration objects and their counts, members, the MCP policy).
var stateActions = []string{"site.", "goal.", "funnel.", "segment.", "dashboard.", "calculated_metric.", "custom_dimension.",
	"channel_rules.", "alert.", "event_webhook.", "member.", "invitation.accepted", "policy.changed", "cross_site.changed"}

// catalogActions change adnek://catalog (the org's calculated metrics, channel rules, custom dimensions, goal metrics).
var catalogActions = []string{"calculated_metric.", "channel_rules.", "custom_dimension.", "goal."}

// ChangesState reports whether an audited action changes a state resource (the app publishes those, audit.Writer.Changed).
func ChangesState(action string) bool {
	return !strings.HasSuffix(action, ".tested") && hasPrefix(action, stateActions)
}

func hasPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// listen is one open subscriptions/listen stream.
type listen struct {
	ss    *mcp.ServerSession
	orgID uint32
	uris  []string
	kick  chan struct{} // cap 1: something is dirty
	mu    sync.Mutex
	dirty map[string]bool
}

// mark marks the URIs of l that a change of action on site (0: the org) touches.
func (l *listen) changed(siteID uint32, action string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, uri := range l.uris {
		switch {
		case uri == "adnek://org/state",
			uri == "adnek://catalog" && hasPrefix(action, catalogActions),
			siteOfURI(uri) != 0 && (siteID == 0 || siteOfURI(uri) == siteID):
			l.dirty[uri] = true
		}
	}
	if len(l.dirty) > 0 {
		select {
		case l.kick <- struct{}{}:
		default:
		}
	}
}

// siteOfURI is the site of adnek://sites/{id}/state, else 0.
func siteOfURI(uri string) uint32 {
	args, ok := siteStateArgs(uri)
	if !ok {
		return 0
	}
	var a struct {
		SiteID uint32 `json:"site_id"`
	}
	_ = json.Unmarshal(args, &a)
	return a.SiteID
}

// listens are the open streams of a process.
type listens struct {
	mu    sync.Mutex
	all   map[*listen]bool
	count map[string]int      // subscriptions per credential (credKey)
	feeds map[ChangeFeed]bool // the feeds changed is subscribed to (follow)
}

func newListens() *listens {
	return &listens{all: map[*listen]bool{}, count: map[string]int{}, feeds: map[ChangeFeed]bool{}}
}

// processListens are shared by /mcp, /mcp/readonly and stdio of a process: one maxSubscriptions per credential,
// whichever endpoint its streams use.
var processListens = newListens()

// follow subscribes ls to feed once (nil: none); every server of the process passes the same feed.
func (ls *listens) follow(feed ChangeFeed) {
	if feed == nil {
		return
	}
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.feeds[feed] {
		return
	}
	if _, err := feed.Subscribe(ls.changed); err != nil {
		slog.Error("mcp: subscribe to state changes", "err", err) // subscriptions still get health changes
		return
	}
	ls.feeds[feed] = true
}

// changed dispatches a change from the feed to the streams of its org.
func (ls *listens) changed(orgID, siteID uint32, action string) {
	ls.mu.Lock()
	var hit []*listen
	for l := range ls.all {
		if l.orgID == orgID {
			hit = append(hit, l)
		}
	}
	ls.mu.Unlock()
	for _, l := range hit {
		l.changed(siteID, action)
	}
}

// add registers l for credential cred unless that exceeds maxSubscriptions; remove undoes it.
func (ls *listens) add(l *listen, cred string) error {
	n := max(1, len(l.uris))
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.count[cred]+n > maxSubscriptions {
		return deniedError("this connection already holds " + strconv.Itoa(ls.count[cred]) + " resource subscriptions (at most " +
			strconv.Itoa(maxSubscriptions) + "); close a subscriptions/listen stream first")
	}
	ls.count[cred] += n
	ls.all[l] = true
	return nil
}

func (ls *listens) remove(l *listen, cred string) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if ls.all[l] {
		delete(ls.all, l)
		if ls.count[cred] -= max(1, len(l.uris)); ls.count[cred] <= 0 {
			delete(ls.count, cred)
		}
	}
}

// reauthKey is the TokenInfo.Extra key of a func that authenticates the request's credential again (verifier, stdio).
const reauthKey = "adnek.reauth"

type reauthFunc = func(context.Context) (authz.Principal, error)

// subscriptions is the receiving middleware of resource subscriptions: it authorizes and registers a
// subscriptions/listen stream and ends it when its credential no longer may read its resources. resources/subscribe
// (before 2026-07-28) is refused: a stateless server keeps no session to notify. So initialize, which only clients
// before 2026-07-28 send, does not advertise resources.subscribe (the SDK sets it for every version once
// SubscribeHandler is set, which subscriptions/listen needs); server/discover still does.
func (t tools) subscriptions(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		switch method {
		case "initialize":
			res, err := next(ctx, method, req)
			if r, ok := res.(*mcp.InitializeResult); ok && r.ProtocolVersion < listenVersion && r.Capabilities != nil && r.Capabilities.Resources != nil {
				r.Capabilities.Resources.Subscribe = false // a copy per result (the SDK's capabilities())
			}
			return res, err
		case "resources/subscribe":
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeMethodNotFound, Message: "resource subscriptions need MCP 2026-07-28: open a subscriptions/listen stream with resourceSubscriptions"}
		case "subscriptions/listen":
		default:
			return next(ctx, method, req)
		}
		r, ok := req.(*mcp.SubscriptionsListenRequest)
		if !ok || r.Params == nil || r.Extra == nil || t.listens == nil {
			return next(ctx, method, req)
		}
		ti := r.Extra.TokenInfo
		p, ok := tokenPrincipal(ti)
		if !ok {
			return nil, errUnauthenticated
		}
		var uris []string
		if r.Params.Notifications != nil {
			uris = slices.Clone(r.Params.Notifications.ResourceSubscriptions)
			slices.Sort(uris)
			uris = slices.Compact(uris)
			r.Params.Notifications.ResourceSubscriptions = uris // the SDK registers these
		}
		// The credential's quota and call limits first: a stream asks for at most maxSubscriptions URIs, so authorizing
		// and auditing them costs at most that many lookups and entries.
		l := &listen{ss: r.Session, orgID: p.OrgID, uris: uris, kick: make(chan struct{}, 1), dirty: map[string]bool{}}
		cred := credKey(p)
		if err := t.listens.add(l, cred); err != nil {
			return nil, err
		}
		defer t.listens.remove(l, cred)
		if err := limits.take(p, 0, time.Now()); err != nil {
			return nil, err
		}
		for _, uri := range uris {
			err := t.authorizeSubscription(ctx, p, uri)
			t.resourceSubscribed(ctx, ti, uri, err)
			if err != nil {
				return nil, err
			}
		}
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		go t.watch(ctx, cancel, l, ti)
		return next(ctx, method, req) // blocks until ctx ends: the client closed the stream, or watch ended it
	}
}

// authorizeSubscription is nil when p may read uri as resources/read would let it: the mirrored tool offered and
// permitted, and for a site's state the site itself.
func (t tools) authorizeSubscription(ctx context.Context, p authz.Principal, uri string) error {
	_, s, _, err := t.authorizeResource(ctx, p, uri)
	if err != nil {
		return err
	}
	if id := siteOfURI(uri); id != 0 {
		_, err = t.sitesOf(ctx, p, s.Perm, id)
	}
	return err
}

// watch sends l's notifications and ends the stream (cancel) when its credential fails a check (audited per URI:
// outcome denied, details.ended) or it is idle. Its health checks run within the connection's query limits.
func (t tools) watch(ctx context.Context, cancel context.CancelFunc, l *listen, ti *mcpauth.TokenInfo) {
	defer cancel() // after a panic too: the stream ends, the client opens a new one
	defer recovered(ctx, "subscriptions/listen")
	p, _ := tokenPrincipal(ti)
	reauth, _ := ti.Extra[reauthKey].(reauthFunc)
	ctx = semantic.WithQueryLimits(ctx, t.o.MaxQueryBytes, t.o.QueryTimeout) // as queryLimits for a resources/read
	tick := time.NewTicker(listenCheck)
	defer tick.Stop()
	last := time.Now()
	health := t.healthMarks(ctx, l)
	var flush <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-l.kick:
			if flush == nil {
				flush = time.After(notifyDelay)
			}
		case <-flush:
			flush = nil
			l.mu.Lock()
			dirty := l.dirty
			l.dirty = map[string]bool{}
			l.mu.Unlock()
			for uri := range dirty {
				if err := l.ss.NotifyResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: uri}); err != nil {
					slog.DebugContext(ctx, "resource updated", "err", err)
				}
				last = time.Now()
			}
		case <-tick.C:
			if err := t.recheck(ctx, l, p, reauth); err != nil {
				slog.InfoContext(ctx, "subscriptions/listen ended", "reason", err.Error())
				for _, uri := range l.uris {
					t.subscriptionEntry(ctx, ti, uri, audit.Denied, map[string]any{"ended": true, "reason": err.Error()})
				}
				cancel()
				return
			}
			if time.Since(last) > listenIdle {
				cancel()
				return
			}
			now := t.healthMarks(ctx, l)
			for id, mark := range now {
				if old, ok := health[id]; ok && old != mark {
					l.changed(id, "site.health")
				}
			}
			health = now
		}
	}
}

// recheck authenticates l's credential again and authorizes each of its URIs: nil while the stream may go on.
func (t tools) recheck(ctx context.Context, l *listen, p authz.Principal, reauth reauthFunc) error {
	if reauth != nil {
		fresh, err := reauth(ctx)
		if err != nil {
			return err
		}
		if fresh.OrgID != p.OrgID || fresh.Cred.ID != p.Cred.ID {
			return errors.New("the credential changed")
		}
		p = fresh
	}
	if !p.Policies[p.OrgID].MCPEnabled {
		return errMCPOff
	}
	for _, uri := range l.uris {
		if err := t.authorizeSubscription(ctx, p, uri); err != nil {
			return err
		}
	}
	return nil
}

// healthMarks is the health of the sites l watches (all of the org's for adnek://org/state): status and whether the
// collector dropped events in the last hour, per site.
func (t tools) healthMarks(ctx context.Context, l *listen) map[uint32]string {
	var ids []uint32
	for _, uri := range l.uris {
		if uri == "adnek://org/state" && t.o.Sites != nil {
			list, err := t.o.Sites.ListSitesByOrg(ctx, l.orgID)
			if err != nil {
				return nil
			}
			ids = ids[:0]
			for _, s := range list {
				ids = append(ids, s.ID)
			}
			break
		}
		if id := siteOfURI(uri); id != 0 {
			ids = append(ids, id)
		}
	}
	out := make(map[uint32]string, len(ids))
	for _, id := range ids {
		h := t.health(ctx, sites.Site{ID: id, OrgID: l.orgID}, nil)
		out[id] = h.Status + "/" + strconv.FormatBool(h.Drops.Dropped > 0)
	}
	return out
}

// resourceSubscribed writes the mcp.tool_called entry of a subscribed URI: the mirrored tool's entry with target_type
// mcp_resource and details.subscribe.
func (t tools) resourceSubscribed(ctx context.Context, ti *mcpauth.TokenInfo, uri string, err error) {
	outcome, d := audit.Success, deniedError("")
	switch {
	case errors.As(err, &d):
		outcome = audit.Denied
	case err != nil:
		outcome = audit.Failure
	}
	t.subscriptionEntry(ctx, ti, uri, outcome, nil)
}

// subscriptionEntry writes an mcp.tool_called entry of subscribed uri with details.subscribe and extra details.
func (t tools) subscriptionEntry(ctx context.Context, ti *mcpauth.TokenInfo, uri, outcome string, extra map[string]any) {
	_, s, args := resourceFor(uri)
	if s == nil {
		return
	}
	p, e, ok := t.callEvent(ctx, ti, s.Name, args, outcome, 0, 0)
	if !ok {
		return
	}
	e.TargetType, e.TargetID = "mcp_resource", uri
	e.Details["resource"], e.Details["subscribe"] = uri, true
	maps.Copy(e.Details, extra)
	t.audit(ctx, p, e)
}
