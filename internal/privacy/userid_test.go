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
