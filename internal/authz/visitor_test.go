package authz

import "testing"

func TestVisitorLevel(t *testing.T) {
	user := func(m Membership) Principal {
		return Principal{Kind: KindUser, UserID: 1, Cred: Credential{Type: CredSession},
			Grants: Grants{Orgs: map[uint32]Membership{1: m}}}
	}
	on, off := Site(1, 10, true), Site(1, 11, false)
	for _, tc := range []struct {
		name  string
		p     Principal
		sites []Resource
		want  bool
	}{
		{"owner, log on", user(Membership{Role: RoleOwner}), []Resource{on}, true},
		{"owner, one site with the log off", user(Membership{Role: RoleOwner}), []Resource{on, off}, false},
		{"analyst without add-on", user(Membership{Role: RoleAnalyst}), []Resource{on}, false},
		{"analyst with add-on", user(Membership{Role: RoleAnalyst, VisitorData: true}), []Resource{on}, true},
		{"no sites", user(Membership{Role: RoleOwner}), nil, false},
		{"other org", user(Membership{Role: RoleOwner}), []Resource{Site(2, 20, true)}, false},
	} {
		if got := VisitorLevel(tc.p, tc.sites...); got != tc.want {
			t.Errorf("%s: VisitorLevel = %v, want %v", tc.name, got, tc.want)
		}
	}
}
