package privacy

import "testing"

func TestUserIDHash(t *testing.T) {
	k := []byte("secret")
	a := UserIDHash(k, 1, "alice@example.com")
	if len(a) != 64 || a != UserIDHash(k, 1, "alice@example.com") {
		t.Fatalf("not a stable hex HMAC: %q", a)
	}
	for _, other := range []string{UserIDHash(k, 2, "alice@example.com"), UserIDHash(k, 1, "bob"), UserIDHash([]byte("x"), 1, "alice@example.com")} {
		if other == a {
			t.Fatal("site, id and key must all change the hash")
		}
	}
}

func TestOrgUserIDHashDomains(t *testing.T) {
	k := []byte("secret")
	org := OrgUserIDHash(k, 7, "alice")
	if org != OrgUserIDHash(k, 7, "alice") || org == OrgUserIDHash(k, 8, "alice") {
		t.Fatal("org hash must be stable per org and differ between orgs")
	}
	if org == UserIDHash(k, 7, "alice") || org == GroupUserIDHash(k, 7, "alice") {
		t.Fatal("org, site and group hashes of equal ids must differ")
	}
}
