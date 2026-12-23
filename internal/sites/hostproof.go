package sites

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/adnek-com/adnek/internal/safe"
)

// Tracking host ownership (docs/tracking/multi-domain.md#verify-the-tracking-domain): an org that sets a tracking host
// gets a claim with a random token (storage: migration 00137). The host is pending until the DNS TXT record
// ChallengeRecord names is found; the first org that verifies owns it, a pending claim blocks nobody. Only DNS is
// asked (no connection to the host), with a timeout.

// ErrTrackingHostTaken means another org verified the tracking host first (a host serves one org only).
var ErrTrackingHostTaken = errors.New("this tracking host is verified by another organization; ask the administrator of this adnek instance if it is yours")

// ErrNoHostClaim means the org has no claim on the host (an operator freed it); the host reads as pending.
var ErrNoHostClaim = errors.New("no claim on the tracking host")

// HostClaim is an org's claim on a tracking host.
type HostClaim struct {
	OrgID    uint32
	Host     string
	Token    string
	Verified bool
}

// ServedHost is the tracking host the snippet, the collector's strict mode and the host policy use: TrackingHost
// once verified, "" while it is pending.
func (s Site) ServedHost() string {
	if s.TrackingHostVerified {
		return s.TrackingHost
	}
	return ""
}

// ChallengeRecord returns the name and value of the DNS TXT record that proves control of the claim's host (the
// format of the SSO domain check, sso.TXTRecord).
func ChallengeRecord(c HostClaim) (name, value string) {
	return "_adnek-challenge." + c.Host, "adnek-verification=" + c.Token
}

// proveTimeout bounds one TXT lookup.
const proveTimeout = 5 * time.Second

// LookupTXT resolves TXT records (net.Resolver.LookupTXT); nil means net.DefaultResolver.
type LookupTXT func(ctx context.Context, name string) ([]string, error)

// ProveHost reports whether the claim's challenge record is published. A missing record is false without an error.
func ProveHost(ctx context.Context, lookup LookupTXT, c HostClaim) (bool, error) {
	if lookup == nil {
		lookup = net.DefaultResolver.LookupTXT
	}
	ctx, cancel := context.WithTimeout(ctx, proveTimeout)
	defer cancel()
	name, want := ChallengeRecord(c)
	recs, err := lookup(ctx, name)
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(recs, func(r string) bool { return strings.TrimSpace(r) == want }), nil
}

// HostProofStore keeps the claims (Postgres).
type HostProofStore interface {
	// PendingTrackingHosts lists up to n claims due for a background check (pending at most 7 days, not checked in
	// the last 10 minutes), across orgs.
	PendingTrackingHosts(ctx context.Context, n int) ([]HostClaim, error)
	// RecordHostProof stores a check: proven marks the claim and the org's sites verified (ErrTrackingHostTaken when
	// another org was first), else it only notes the check time.
	RecordHostProof(ctx context.Context, orgID uint32, host string, proven bool) error
}

// HostProofJob re-checks pending claims in the background, so a host is verified soon after its record appears
// without anyone pressing Verify. Rate-limited: hostProofBatch lookups every hostProofInterval, each claim at most
// every 10 minutes and for 7 days (then only the Verify action checks it).
// ponytail: every worker pod runs it without a lock; a repeated lookup is harmless and the batch keeps DNS load small.
type HostProofJob struct {
	Store  HostProofStore
	Lookup LookupTXT // nil: net.DefaultResolver
	Log    *slog.Logger
}

const (
	hostProofInterval = 2 * time.Minute
	hostProofBatch    = 20
)

// Run checks every hostProofInterval until ctx is done (ctx: system scope).
func (j *HostProofJob) Run(ctx context.Context) error {
	safe.Every(ctx, hostProofInterval, hostProofInterval, j.Log, "tracking host verification", j.RunOnce)
	return nil
}

// RunOnce checks one batch of due claims.
func (j *HostProofJob) RunOnce(ctx context.Context) error {
	claims, err := j.Store.PendingTrackingHosts(ctx, hostProofBatch)
	if err != nil {
		return err
	}
	for _, c := range claims {
		ok, err := ProveHost(ctx, j.Lookup, c)
		if err != nil {
			j.Log.DebugContext(ctx, "tracking host lookup", "host", c.Host, "err", err)
		}
		switch err := j.Store.RecordHostProof(ctx, c.OrgID, c.Host, ok); {
		case errors.Is(err, ErrTrackingHostTaken):
			_ = j.Store.RecordHostProof(ctx, c.OrgID, c.Host, false) // checked; the Verify action explains why
		case err != nil:
			return err
		case ok:
			j.Log.InfoContext(ctx, "tracking host verified", "org", c.OrgID, "host", c.Host)
		}
	}
	return nil
}
