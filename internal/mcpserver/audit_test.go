package mcpserver

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/adnek-com/adnek/internal/audit"
	"github.com/adnek-com/adnek/internal/auth"
	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/iam"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/sites"
)

type auditSink struct {
	mu     sync.Mutex
	events []audit.Event
}

func (s *auditSink) InsertAuditEvent(_ context.Context, e audit.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	return nil
}

func (s *auditSink) take() []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.events
	s.events = nil
	return out
}

// visitsVerifier: a service token of org 1 with visits:read and visitor data.
type visitsVerifier struct{}

func (visitsVerifier) VerifyToken(context.Context, string) (authz.Principal, error) {
	return authz.Principal{Kind: authz.KindServiceAccount, ServiceAccountID: 5, OrgID: 1,
		Cred:   authz.Credential{Type: authz.CredServiceToken, ID: 10, Scopes: []authz.Permission{authz.StatsRead, authz.VisitsRead}},
		Grants: authz.Grants{Orgs: map[uint32]authz.Membership{1: {Role: authz.RoleAdmin, VisitorData: true}}}, Policies: testPolicies}, nil
}

func (visitsVerifier) AuthenticateSession(context.Context, string) (authz.Principal, iam.Session, error) {
	return authz.Principal{}, iam.Session{}, iam.ErrUnauthenticated
}

// TestVisitorLevelAudited: query and run_funnel write a visits.read audit event when they group or filter by a
// visitor-level dimension, as REST does, and none for aggregate reads.
func TestVisitorLevelAudited(t *testing.T) {
	sink := &auditSink{}
	steps := []sites.FunnelStep{{Type: "path_equals", Value: "/"}}
	run := func(context.Context, semantic.Scope, sites.FunnelDefinition, semantic.FunnelRun) (*semantic.FunnelResult, error) {
		return &semantic.FunnelResult{Unit: "visits"}, nil
	}
	srv := httptest.NewServer(Handler(Options{Sites: fakeSites{1: {{ID: 1, OrgID: 1, VisitorLogEnabled: true}}}, Engine: &fakeEngine{},
		Auth: auth.New(visitsVerifier{}, nil), Audit: &audit.Writer{Store: sink}, RunFunnel: run,
		Funnels: fakeFunnelStore{{ID: 5, OrgID: 1, SiteID: 1, FunnelDefinition: sites.FunnelDefinition{Steps: steps}}}}))
	t.Cleanup(srv.Close)
	cs := connect(t, srv.URL, "visits")
	byUser := []map[string]any{{"dimension": "user_id", "op": "eq", "values": []string{"x"}}}

	q := map[string]any{"site_ids": []int{1}, "from": "2026-01-01", "to": "2026-01-31", "metrics": []string{"visitors"}}
	if res, text := call(t, cs, "query", q); res.IsError {
		t.Fatalf("aggregate query: %s", text)
	}
	if ev := sink.take(); len(ev) != 0 {
		t.Errorf("aggregate query audited: %+v", ev)
	}
	q["dimensions"] = []string{"user_id"}
	if res, text := call(t, cs, "query", q); res.IsError {
		t.Fatalf("visitor-level query: %s", text)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].Action != "visits.read" || ev[0].TargetType != "query" || ev[0].OrgID != 1 ||
		ev[0].ActorType != audit.ActorServiceAccount || ev[0].CredentialID != 10 {
		t.Errorf("visitor-level query audit = %+v", ev)
	}

	f := map[string]any{"site_id": 1, "funnel_id": 5, "from": "2026-03-01", "to": "2026-03-31"}
	if res, text := call(t, cs, "run_funnel", f); res.IsError {
		t.Fatalf("aggregate funnel: %s", text)
	}
	if ev := sink.take(); len(ev) != 0 {
		t.Errorf("aggregate funnel audited: %+v", ev)
	}
	f["filters"] = byUser
	if res, text := call(t, cs, "run_funnel", f); res.IsError {
		t.Fatalf("visitor-level funnel: %s", text)
	}
	if ev := sink.take(); len(ev) != 1 || ev[0].Action != "visits.read" || ev[0].TargetType != "funnel" {
		t.Errorf("visitor-level funnel audit = %+v", ev)
	}
}
