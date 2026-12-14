//go:build integration

package postgres

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/audit"
)

// TestAuditList checks the audit viewer query: org scoping, keyset pagination across a partition boundary with
// equal timestamps, every filter, LIKE escaping, actor names and truncated IPs.
func TestAuditList(t *testing.T) {
	ctx, _, db := setup(t)
	orgA, err := db.CreateOrg(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := db.CreateOrg(ctx, "B")
	if err != nil {
		t.Fatal(err)
	}
	var userID, saID int64
	if err := db.Pool.QueryRow(ctx, `INSERT INTO users (email, name) VALUES ('a_b@a.example', 'Ada') RETURNING id`).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	if err := db.Pool.QueryRow(ctx, `INSERT INTO service_accounts (org_id, name, role) VALUES ($1, 'deploy-bot', 'viewer') RETURNING id`,
		orgA.ID).Scan(&saID); err != nil {
		t.Fatal(err)
	}

	// Four events of org A around the start of the month after next (two partitions), two at the same instant.
	now := time.Now().UTC()
	boundary := time.Date(now.Year(), now.Month()+2, 1, 0, 0, 0, 0, time.UTC) // between the two partitions ahead
	raw := func(org any, at time.Time, action, label string) {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (org_id, occurred_at, actor_type, actor_label, action, outcome)
			VALUES ($1, $2, 'cli', $3, $4, 'success')`, org, at, label, action); err != nil {
			t.Fatal(err)
		}
	}
	raw(orgA.ID, boundary.Add(-time.Microsecond), "member.added", "axb@a.example")
	raw(orgA.ID, boundary, "member.removed", "cli")
	raw(orgA.ID, boundary, "member.role_changed", "cli")
	raw(orgA.ID, boundary.Add(time.Microsecond), "token.created", "cli")
	raw(orgB.ID, boundary, "member.added", "a_b@a.example") // other org
	raw(nil, boundary, "member.added", "a_b@a.example")     // instance-level

	page := func(f audit.Filter) []audit.Record {
		t.Helper()
		f.OrgID = orgA.ID
		if f.From.IsZero() {
			f.From, f.To = boundary.Add(-time.Hour), boundary.Add(time.Hour)
		}
		if f.Limit == 0 {
			f.Limit = 100
		}
		recs, err := db.ListAuditEvents(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		return recs
	}
	actions := func(recs []audit.Record) []string {
		out := make([]string, len(recs))
		for i, r := range recs {
			out[i] = r.Action
		}
		return out
	}

	all := page(audit.Filter{})
	if len(all) != 4 || all[0].Action != "token.created" || all[3].Action != "member.added" || all[0].OrgID != orgA.ID {
		t.Fatalf("org A = %v", actions(all))
	}
	// Keyset pages of one row walk every event exactly once, in the same order.
	var walked []int64
	f := audit.Filter{Limit: 1}
	for range 10 {
		recs := page(f)
		if len(recs) == 0 {
			break
		}
		walked = append(walked, recs[0].ID)
		f.BeforeAt, f.BeforeID = recs[0].OccurredAt, recs[0].ID
	}
	want := make([]int64, len(all))
	for i, r := range all {
		want[i] = r.ID
	}
	if !slices.Equal(walked, want) {
		t.Errorf("paged ids = %v, want %v", walked, want)
	}
	// The range is half-open and selects partitions.
	if got := page(audit.Filter{From: boundary, To: boundary.Add(time.Hour)}); len(got) != 3 {
		t.Errorf("[boundary, +1h) = %v", actions(got))
	}
	if got := page(audit.Filter{From: boundary.Add(-time.Hour), To: boundary}); len(got) != 1 || got[0].Action != "member.added" {
		t.Errorf("[-1h, boundary) = %v", actions(got))
	}

	// Filters.
	if got := actions(page(audit.Filter{ActionPrefix: "member."})); len(got) != 3 || slices.Contains(got, "token.created") {
		t.Errorf("member. = %v", got)
	}
	if got := actions(page(audit.Filter{ActionPrefix: "member.removed"})); !slices.Equal(got, []string{"member.removed"}) {
		t.Errorf("exact action = %v", got)
	}
	if got := page(audit.Filter{Actor: "a_b"}); len(got) != 0 { // "_" is literal: axb@ must not match
		t.Errorf("escaped actor search = %v", actions(got))
	}
	if got := page(audit.Filter{Actor: "AXB@"}); len(got) != 1 {
		t.Errorf("case-insensitive actor search = %v", actions(got))
	}
	if got := page(audit.Filter{Outcomes: []string{audit.Failure, audit.Denied}}); len(got) != 0 {
		t.Errorf("failures = %v", actions(got))
	}

	// Events through the writer path: actor names, credentials, targets, sites, IPs.
	w := &audit.Writer{Store: db}
	w.Write(ctx, audit.Event{OrgID: orgA.ID, ActorType: audit.ActorUser, ActorID: userID, ActorLabel: "a_b@a.example",
		CredentialType: "personal_token", CredentialID: 77, Action: "authz.denied", Outcome: audit.Denied, TargetType: "site",
		TargetID: "9", SiteID: 9, IP: netip.MustParseAddr("192.0.2.77"), UserAgent: "Firefox on Linux",
		Details: map[string]any{"permission": "goals:write"}})
	w.Write(ctx, audit.Event{OrgID: orgA.ID, ActorType: audit.ActorServiceAccount, ActorID: saID, ActorLabel: "deploy-bot",
		CredentialType: "oauth", CredentialID: 5, OAuthClientID: "https://client.example/meta.json", Action: "site.updated"})
	recent := audit.Filter{From: now.Add(-time.Hour), To: now.Add(time.Hour)}
	got := page(recent)
	if len(got) != 2 {
		t.Fatalf("recent = %v", actions(got))
	}
	sa, user := got[0], got[1]
	if user.ActorName != "Ada" || user.IP != "192.0.2.77" || user.SiteID != 9 || user.Details["permission"] != "goals:write" ||
		user.Outcome != audit.Denied || user.CredentialID != 77 {
		t.Errorf("user event = %+v", user)
	}
	if sa.ActorName != "deploy-bot" || sa.OAuthClientID != "https://client.example/meta.json" || sa.Details != nil {
		t.Errorf("service account event = %+v", sa)
	}
	for name, f := range map[string]audit.Filter{
		"actor":  {ActorType: audit.ActorUser, ActorID: userID},
		"token":  {TokenID: 77},
		"target": {TargetType: "site", TargetID: "9"},
		"site":   {SiteID: 9},
		"denied": {Outcomes: []string{audit.Denied, audit.Failure}},
		"name":   {Actor: "ad"},
	} {
		f.From, f.To = recent.From, recent.To
		if got := page(f); len(got) != 1 || got[0].ID != user.ID {
			t.Errorf("filter %s = %v", name, actions(got))
		}
	}
	if got := page(audit.Filter{From: recent.From, To: recent.To, TokenID: 5}); len(got) != 0 { // OAuth grant id, not a token
		t.Errorf("token filter matched a non-token credential: %v", actions(got))
	}
	// After 30 days the IP is shown as its network.
	if _, err := db.TruncateAuditIPs(ctx, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := page(audit.Filter{From: recent.From, To: recent.To, Outcomes: []string{audit.Denied}}); len(got) != 1 || got[0].IP != "192.0.2.0/24" {
		t.Errorf("truncated ip = %+v", got)
	}
}

// TestCountByCredential: an org's events of one action per credential type and window; other orgs, other actions
// and older events are not counted.
func TestCountByCredential(t *testing.T) {
	ctx, _, db := setup(t)
	orgA, err := db.CreateOrg(ctx, "A")
	if err != nil {
		t.Fatal(err)
	}
	orgB, err := db.CreateOrg(ctx, "B")
	if err != nil {
		t.Fatal(err)
	}
	// "now" is the 11th of next month: every event falls into a partition created ahead (this month and the next two).
	m := time.Now().UTC()
	now := time.Date(m.Year(), m.Month()+1, 11, 0, 0, 0, 0, time.UTC)
	add := func(org uint32, ago time.Duration, action string, cred any) {
		t.Helper()
		if _, err := db.Pool.Exec(ctx, `INSERT INTO audit_events (org_id, occurred_at, actor_type, action, outcome, credential_type)
			VALUES ($1, $2, 'user', $3, 'success', $4)`, org, now.Add(-ago), action, cred); err != nil {
			t.Fatal(err)
		}
	}
	add(orgA.ID, time.Hour, "mcp.tool_called", "oauth")
	add(orgA.ID, 2*time.Hour, "mcp.tool_called", "oauth")
	add(orgA.ID, 3*24*time.Hour, "mcp.tool_called", "oauth")
	add(orgA.ID, 3*24*time.Hour, "mcp.tool_called", "personal_token")
	add(orgA.ID, time.Hour, "mcp.tool_called", nil)
	add(orgA.ID, 20*24*time.Hour, "mcp.tool_called", "oauth") // older than both windows
	add(orgA.ID, time.Hour, "member.added", "oauth")
	add(orgB.ID, time.Hour, "mcp.tool_called", "oauth")
	got, err := db.CountByCredential(ctx, orgA.ID, "mcp.tool_called", now.Add(-24*time.Hour), now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || !slices.Equal(got["oauth"], []int64{2, 3}) || !slices.Equal(got["personal_token"], []int64{0, 1}) ||
		!slices.Equal(got[""], []int64{1, 1}) {
		t.Errorf("counts = %v", got)
	}
}
