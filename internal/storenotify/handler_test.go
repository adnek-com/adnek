package storenotify

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/sites"
)

// testCA is a test chain shaped like Apple's: root, WWDR-like intermediate (oidAppleIntermediate), signing leaf
// (oidAppleLeaf).
type testCA struct {
	roots *x509.CertPool
	x5c   []string
	key   *ecdsa.PrivateKey
}

func newTestCA(t *testing.T, leafExt bool) testCA {
	t.Helper()
	cert := func(tmpl, parent *x509.Certificate, pub, signer any) *x509.Certificate {
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, pub, signer)
		if err != nil {
			t.Fatal(err)
		}
		c, _ := x509.ParseCertificate(der)
		return c
	}
	key := func() *ecdsa.PrivateKey { k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader); return k }
	now := time.Now()
	ca := func(n int64, name string) *x509.Certificate {
		return &x509.Certificate{SerialNumber: big.NewInt(n), Subject: pkix.Name{CommonName: name}, NotBefore: now.Add(-time.Hour),
			NotAfter: now.Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	}
	rk, ik, lk := key(), key(), key()
	rootT := ca(1, "Test Root")
	root := cert(rootT, rootT, &rk.PublicKey, rk)
	interT := ca(2, "Test WWDR")
	interT.ExtraExtensions = []pkix.Extension{{Id: oidAppleIntermediate, Value: []byte{5, 0}}}
	inter := cert(interT, root, &ik.PublicKey, rk)
	leafT := &x509.Certificate{SerialNumber: big.NewInt(3), Subject: pkix.Name{CommonName: "Test signing"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), KeyUsage: x509.KeyUsageDigitalSignature}
	if leafExt {
		leafT.ExtraExtensions = []pkix.Extension{{Id: oidAppleLeaf, Value: []byte{5, 0}}}
	}
	leaf := cert(leafT, inter, &lk.PublicKey, ik)
	p := x509.NewCertPool()
	p.AddCert(root)
	b64 := base64.StdEncoding.EncodeToString
	return testCA{roots: p, x5c: []string{b64(leaf.Raw), b64(inter.Raw), b64(root.Raw)}, key: lk}
}

func (ca testCA) sign(t *testing.T, v any) string {
	t.Helper()
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: ca.key}, (&jose.SignerOptions{}).WithHeader("x5c", ca.x5c))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(v)
	jws, err := s.Sign(b)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}

// memStore is an in-memory Store.
type memStore struct {
	eps  map[string]sites.StoreEndpoint // by hash
	keys map[string]bool                // site|store|key
}

func (m *memStore) StoreEndpoint(_ context.Context, store, hash string) (sites.StoreEndpoint, error) {
	if e, ok := m.eps[hash]; ok && e.Store == store {
		return e, nil
	}
	return sites.StoreEndpoint{}, sites.ErrStoreEndpointNotFound
}

func (m *memStore) RememberStore(_ context.Context, _ uint32, store, key string, _ bool) (bool, error) {
	if m.keys[store+key] {
		return false, nil
	}
	m.keys[store+key] = true
	return true, nil
}

func (m *memStore) SeenStore(_ context.Context, _ uint32, store, key string) (bool, error) {
	return m.keys[store+key], nil
}

func (m *memStore) ForgetStore(_ context.Context, _ uint32, store, key string) (bool, error) {
	had := m.keys[store+key]
	delete(m.keys, store+key)
	return had, nil
}

func (m *memStore) StoreReceived(context.Context, uint32, string, time.Time) error { return nil }

// memSink records accepted events; retry makes it refuse with a retry.
type memSink struct {
	got   []event.WireEvent
	retry bool
}

func (s *memSink) AcceptServer(_ *http.Request, _ uint32, ws []event.WireEvent) (bool, error) {
	if s.retry {
		return true, errors.New("queue down")
	}
	s.got = append(s.got, ws...)
	return false, nil
}

type oneSite struct{ s sites.Site }

func (o oneSite) Lookup(_ context.Context, id uint32) (sites.Site, bool) { return o.s, id == o.s.ID }

func hashOf(tok string) string { s := sha256.Sum256([]byte(tok)); return hex.EncodeToString(s[:]) }

type fixture struct {
	h    *Handler
	mux  *http.ServeMux
	sink *memSink
	ca   testCA
	gkey *rsa.PrivateKey
}

func newFixture(t *testing.T) *fixture {
	ca := newTestCA(t, true)
	gkey, _ := rsa.GenerateKey(rand.Reader, 2048)
	st := &memStore{eps: map[string]sites.StoreEndpoint{
		hashOf("appletok"):   {OrgID: 1, SiteID: 7, Store: Apple, Enabled: true},
		hashOf("googletok"):  {OrgID: 1, SiteID: 7, Store: Google, Enabled: true, ServiceAccount: "push@proj.iam.gserviceaccount.com"},
		hashOf("googleopen"): {OrgID: 1, SiteID: 7, Store: Google, Enabled: true},
		hashOf("offtok"):     {OrgID: 1, SiteID: 7, Store: Apple, Enabled: false},
	}, keys: map[string]bool{}}
	sink := &memSink{}
	h := &Handler{Store: st, Sink: sink, Sites: oneSite{sites.Site{ID: 7, OrgID: 1, Kind: sites.KindApp, Domain: "com.example.shop"}},
		BaseURL: "https://adnek.example", AppleRoots: ca.roots, GoogleKeys: &oidc.StaticKeySet{PublicKeys: []crypto.PublicKey{&gkey.PublicKey}}}
	mux := http.NewServeMux()
	h.Routes(mux)
	return &fixture{h: h, mux: mux, sink: sink, ca: ca, gkey: gkey}
}

func (f *fixture) post(path, body, authz string) int {
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if authz != "" {
		r.Header.Set("Authorization", authz)
	}
	w := httptest.NewRecorder()
	f.mux.ServeHTTP(w, r)
	return w.Code
}

// apple posts a notification signed by ca with a subscription transaction of the given offer and price.
func (f *fixture) apple(t *testing.T, ca testCA, typ, subtype, id, bundle, env string, trial bool) int {
	t.Helper()
	now := time.Now()
	tx := map[string]any{"originalTransactionId": "1000", "productId": "pro_monthly", "type": appleSubscription,
		"appAccountToken": "8e1c7c8e-0000-4000-8000-000000000001", "price": 9990, "currency": "EUR",
		"purchaseDate": now.UnixMilli(), "expiresDate": now.AddDate(0, 1, 0).UnixMilli()}
	if trial {
		tx["offerType"], tx["offerDiscountType"] = 1, "FREE_TRIAL"
	}
	n := map[string]any{"notificationType": typ, "subtype": subtype, "notificationUUID": id, "signedDate": now.UnixMilli(),
		"data": map[string]any{"bundleId": bundle, "environment": env, "signedTransactionInfo": ca.sign(t, tx)}}
	body, _ := json.Marshal(map[string]string{"signedPayload": ca.sign(t, n)})
	return f.post(Path+"apple/appletok", string(body), "")
}

func names(ws []event.WireEvent) []string {
	out := make([]string, len(ws))
	for i, w := range ws {
		out[i] = w.Name
	}
	return out
}

func TestAppleNotifications(t *testing.T) {
	f := newFixture(t)
	steps := []struct {
		typ, sub, id string
		trial        bool
		status       int
		want         string // the event sent, "" none
	}{
		{"SUBSCRIBED", "INITIAL_BUY", "n1", true, 200, event.TrialStarted},
		{"SUBSCRIBED", "INITIAL_BUY", "n1", true, 200, ""},                         // resent: counted once
		{"DID_CHANGE_RENEWAL_STATUS", "AUTO_RENEW_DISABLED", "n2", false, 200, ""}, // cancelling a trial: no paid churn
		{"DID_RENEW", "", "n3", false, 200, event.TrialConverted},
		{"DID_RENEW", "", "n4", false, 200, event.SubscriptionRenewed},
		{"DID_FAIL_TO_RENEW", "GRACE_PERIOD", "n5", false, 200, ""},
		{"DID_CHANGE_RENEWAL_STATUS", "AUTO_RENEW_DISABLED", "n6", false, 200, event.SubscriptionCancelled},
		{"REFUND", "", "n7", false, 200, event.SubscriptionRefunded},
		{"EXPIRED", "BILLING_RETRY", "n8", false, 200, event.SubscriptionCancelled},
	}
	for _, s := range steps {
		before := len(f.sink.got)
		if got := f.apple(t, f.ca, s.typ, s.sub, s.id, "com.example.shop", "Production", s.trial); got != s.status {
			t.Fatalf("%s %s: status %d, want %d", s.typ, s.id, got, s.status)
		}
		sent := names(f.sink.got[before:])
		if want := []string{s.want}; s.want == "" && len(sent) != 0 || s.want != "" && (len(sent) != 1 || sent[0] != want[0]) {
			t.Errorf("%s %s: sent %v, want %q", s.typ, s.id, sent, s.want)
		}
	}
	conv := f.sink.got[1] // trial_converted
	if conv.Props[event.PropAmount] != "9.99" || conv.Props[event.PropCurrency] != "EUR" || conv.Props[event.PropPlan] != "pro_monthly" ||
		conv.Props[event.PropInterval] != "month" || conv.UID != "8e1c7c8e-0000-4000-8000-000000000001" || !conv.Consent ||
		conv.URL != "app://com.example.shop/" || conv.SDK != "app-store/1" || conv.Type != event.TypeEvent {
		t.Errorf("trial_converted = %+v", conv)
	}
	if _, ok := f.sink.got[0].Props[event.PropAmount]; ok {
		t.Errorf("trial_started carries an amount: %v", f.sink.got[0].Props)
	}

	// Not counted: sandbox and test notifications, another app (400), another trust root (401), unknown or turned-off
	// endpoints (404).
	n := len(f.sink.got)
	if got := f.apple(t, f.ca, "DID_RENEW", "", "s1", "com.example.shop", "Sandbox", false); got != 200 {
		t.Errorf("sandbox: %d", got)
	}
	if got := f.apple(t, f.ca, "DID_RENEW", "", "x1", "com.other.app", "Production", false); got != 400 {
		t.Errorf("other app: %d", got)
	}
	if got := f.apple(t, newTestCA(t, true), "DID_RENEW", "", "x2", "com.example.shop", "Production", false); got != 401 {
		t.Errorf("other root: %d", got)
	}
	if got := f.apple(t, newTestCA(t, false), "DID_RENEW", "", "x3", "com.example.shop", "Production", false); got != 401 {
		t.Errorf("leaf without Apple's marker: %d", got)
	}
	if got := f.post(Path+"apple/nope", `{}`, ""); got != 404 {
		t.Errorf("unknown token: %d", got)
	}
	if got := f.post(Path+"apple/offtok", `{}`, ""); got != 404 {
		t.Errorf("turned off: %d", got)
	}
	if len(f.sink.got) != n {
		t.Errorf("sent %v", names(f.sink.got[n:]))
	}

	// A refused event (queue down) is answered 503 and processed again when the store resends it.
	f.sink.retry = true
	if got := f.apple(t, f.ca, "DID_RENEW", "", "r1", "com.example.shop", "Production", false); got != 503 {
		t.Errorf("queue down: %d", got)
	}
	f.sink.retry = false
	if got := f.apple(t, f.ca, "DID_RENEW", "", "r1", "com.example.shop", "Production", false); got != 200 || len(f.sink.got) != n+1 {
		t.Errorf("resent after 503: %d, sent %v", got, names(f.sink.got[n:]))
	}
}

func TestGoogleNotifications(t *testing.T) {
	f := newFixture(t)
	path := Path + "google/googletok"
	token := func(aud, email string) string {
		s, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: f.gkey}, nil)
		c := map[string]any{"iss": "https://accounts.google.com", "aud": aud, "email": email, "email_verified": true,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix()}
		raw, _ := jwt.Signed(s).Claims(c).Serialize()
		return "Bearer " + raw
	}
	push := func(id string, n map[string]any) string {
		data, _ := json.Marshal(n)
		b, _ := json.Marshal(map[string]any{"message": map[string]any{"messageId": id, "data": base64.StdEncoding.EncodeToString(data)}})
		return string(b)
	}
	sub := func(typ int) map[string]any {
		return map[string]any{"packageName": "com.example.shop", "eventTimeMillis": "1700000000000",
			"subscriptionNotification": map[string]any{"notificationType": typ, "purchaseToken": "tok", "subscriptionId": "pro"}}
	}
	ok := token("https://adnek.example"+path, "push@proj.iam.gserviceaccount.com")
	for _, tc := range []struct {
		id, authz string
		n         map[string]any
		status    int
		want      string
	}{
		{"1", ok, sub(4), 200, event.SubscriptionStarted},
		{"1", ok, sub(4), 200, ""}, // resent
		{"2", ok, sub(2), 200, event.SubscriptionRenewed},
		{"3", ok, sub(3), 200, event.SubscriptionCancelled},
		{"4", ok, sub(12), 200, event.SubscriptionRefunded},
		{"5", ok, sub(5), 200, ""}, // on hold
		{"6", ok, map[string]any{"packageName": "com.example.shop", "testNotification": map[string]any{"version": "1.0"}}, 200, ""},
		{"7", token("https://adnek.example/other", "push@proj.iam.gserviceaccount.com"), sub(2), 401, ""},
		{"8", token("https://adnek.example"+path, "evil@proj.iam.gserviceaccount.com"), sub(2), 401, ""},
		{"9", "", sub(2), 401, ""},
	} {
		before := len(f.sink.got)
		if got := f.post(path, push(tc.id, tc.n), tc.authz); got != tc.status {
			t.Errorf("message %s: status %d, want %d", tc.id, got, tc.status)
		}
		sent := names(f.sink.got[before:])
		if tc.want == "" && len(sent) != 0 || tc.want != "" && (len(sent) != 1 || sent[0] != tc.want) {
			t.Errorf("message %s: sent %v, want %q", tc.id, sent, tc.want)
		}
	}
	// Without a service account any Google-issued token for the URL would pass; such an endpoint refuses all.
	open := Path + "google/googleopen"
	if got := f.post(open, push("10", sub(2)), token("https://adnek.example"+open, "anyone@else.iam.gserviceaccount.com")); got != 401 {
		t.Errorf("endpoint without service account: status %d, want 401", got)
	}
	started := f.sink.got[0]
	if started.Props[event.PropPlan] != "pro" || started.UID != "" || started.SDK != "google-play/1" || started.Props[event.PropAmount] != "" {
		t.Errorf("subscription_started = %+v", started)
	}
}

func TestInterval(t *testing.T) {
	day := 24 * time.Hour
	for d, want := range map[time.Duration]string{day: "day", 7 * day: "week", 31 * day: "month", 28 * day: "month",
		92 * day: "quarter", 365 * day: "year", 182 * day: "", 0: ""} {
		if got := interval(d); got != want {
			t.Errorf("interval(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestAppleRoot(t *testing.T) {
	if AppleRoots() == nil {
		t.Fatal("no Apple root")
	}
}
