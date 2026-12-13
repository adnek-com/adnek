package authz

import (
	"context"
	"testing"
)

// Row-level security scope (SEC-05): a request starts with no org, Scope sets it for every holder of the context,
// System is every org and never reachable through Scope, an org-bound principal wins over the request slot.
type testKey struct{}

func TestTenant(t *testing.T) {
	bg := context.Background()
	if Tenant(bg) != 0 || Tenant(System(bg)) != AllOrgs || Tenant(WithTenant(bg, 7)) != 7 {
		t.Fatal("fixed scopes")
	}
	req := WithRequestTenant(bg)
	child := context.WithValue(req, testKey{}, 1) // derived before Scope: shares the slot
	if Tenant(req) != 0 {
		t.Error("a request starts with no org")
	}
	Scope(req, 3)
	if Tenant(child) != 3 {
		t.Errorf("child sees %d, want 3", Tenant(child))
	}
	Scope(req, AllOrgs)
	Scope(req, 0)
	if Tenant(req) != 3 {
		t.Errorf("Scope accepted AllOrgs or 0: %d", Tenant(req))
	}
	Scope(bg, 5) // no slot: no-op
	if Tenant(bg) != 0 {
		t.Error("Scope changed a context without a request slot")
	}
	if got := Tenant(WithPrincipal(req, Principal{OrgID: 9})); got != 9 {
		t.Errorf("org-bound principal = %d, want 9", got)
	}
	if got := Tenant(WithTenant(req, 4)); got != 4 {
		t.Errorf("WithTenant over a request = %d, want 4", got)
	}
}
