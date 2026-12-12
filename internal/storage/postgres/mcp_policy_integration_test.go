//go:build integration

package postgres

import "testing"

// TestIntegrationMCPWritePolicy: the org MCP write policy (migration 00043) is off for new orgs and round-trips.
func TestIntegrationMCPWritePolicy(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	pol, err := db.OrgPolicy(ctx, org.ID)
	if err != nil || pol.MCPWriteEnabled || !pol.MCPEnabled {
		t.Fatalf("new org policy = %+v, %v", pol, err)
	}
	pol.MCPWriteEnabled = true
	if err := db.UpdateOrgPolicy(ctx, org.ID, pol, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := db.OrgPolicy(ctx, org.ID); err != nil || !got.MCPWriteEnabled {
		t.Fatalf("after update = %+v, %v", got, err)
	}
}
