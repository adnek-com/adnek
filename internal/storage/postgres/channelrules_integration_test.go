//go:build integration

package postgres

import (
	"errors"
	"reflect"
	"testing"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/sites"
)

// Migration 00084: custom channel rules are one ordered list per org, validated, tenant-scoped.
func TestIntegrationChannelRules(t *testing.T) {
	ctx, _, db := setup(t)
	org, err := db.CreateOrg(ctx, "Acme")
	if err != nil {
		t.Fatal(err)
	}
	other, err := db.CreateOrg(ctx, "Other")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := db.ChannelRules(ctx, org.ID); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("no rules yet = %#v, %v", got, err)
	}
	rules := []sites.ChannelRule{
		{Name: "Influencer", Conditions: []sites.ChannelCondition{{Field: "utm_medium", Op: "eq", Value: "influencer"}}},
		{Name: "Newsletter", Conditions: []sites.ChannelCondition{{Field: "referrer_host", Op: "ends_with", Value: ".substack.com"}, {Field: "channel", Op: "eq", Value: "other_websites"}}},
	}
	if err := db.SetChannelRules(ctx, org.ID, rules); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ChannelRules(ctx, org.ID); err != nil || !reflect.DeepEqual(got, rules) {
		t.Fatalf("rules = %+v, %v", got, err)
	}
	// Replacing keeps the new order.
	rules[0], rules[1] = rules[1], rules[0]
	if err := db.SetChannelRules(ctx, org.ID, rules); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ChannelRules(ctx, org.ID); !reflect.DeepEqual(got, rules) {
		t.Errorf("replaced = %+v", got)
	}
	bad := []sites.ChannelRule{{Name: "x", Conditions: []sites.ChannelCondition{{Field: "path", Op: "eq", Value: "/"}}}}
	if err := db.SetChannelRules(ctx, org.ID, bad); !errors.Is(err, sites.ErrInvalidChannelRules) {
		t.Errorf("invalid rules: %v", err)
	}
	// Row-level security: a request scoped to the other org neither sees nor overwrites this org's rules.
	if got, err := db.ChannelRules(authz.WithTenant(ctx, other.ID), org.ID); err != nil || len(got) != 0 {
		t.Errorf("cross-tenant read = %+v, %v", got, err)
	}
	if err := db.SetChannelRules(authz.WithTenant(ctx, other.ID), org.ID, nil); err == nil {
		t.Error("cross-tenant write succeeded")
	}
	if got, _ := db.ChannelRules(ctx, org.ID); len(got) != 2 {
		t.Errorf("after cross-tenant write = %+v", got)
	}
	if err := db.SetChannelRules(ctx, org.ID, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ChannelRules(ctx, org.ID); len(got) != 0 {
		t.Errorf("cleared = %+v", got)
	}
}
