package storenotify

import (
	"crypto/x509"
	"crypto/x509/pkix"
	_ "embed"
	"encoding/asn1"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/go-jose/go-jose/v4"

	"github.com/adnek-com/adnek/internal/event"
)

// App Store Server Notifications V2 (https://developer.apple.com/documentation/appstoreservernotifications): the body
// is {"signedPayload": "<JWS>"}; the JWS (ES256) carries its certificate chain in x5c, which must lead to Apple Root
// CA - G3. The payload's transaction (data.signedTransactionInfo) is a JWS of its own, signed the same way.

// appleRootG3 is Apple Root CA - G3 (DER; SHA-256 63343abfb89a6a03ebb57e9b3f5fa7be7c4f5c756f3017b3a8c488c3653e9179),
// from https://www.apple.com/certificateauthority/.
//
//go:embed AppleRootCA-G3.cer
var appleRootG3 []byte

// AppleRoots returns the trust anchor of App Store notifications: Apple Root CA - G3.
func AppleRoots() *x509.CertPool {
	root, err := x509.ParseCertificate(appleRootG3)
	if err != nil {
		panic("storenotify: embedded Apple root: " + err.Error())
	}
	p := x509.NewCertPool()
	p.AddCert(root)
	return p
}

// Apple's marker extensions: the signing (leaf) certificate of App Store receipts and notifications, and the Apple
// Worldwide Developer Relations intermediate that issues it.
var (
	oidAppleLeaf         = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 11, 1}
	oidAppleIntermediate = asn1.ObjectIdentifier{1, 2, 840, 113635, 100, 6, 2, 1}
)

// errSignature is every failed signature or chain check (answered 401, never detailed to the caller).
var errSignature = errors.New("invalid signature")

// verifyApple checks the JWS signed with an Apple certificate chain against roots at now and returns its payload.
func verifyApple(jws string, roots *x509.CertPool, now time.Time) ([]byte, error) {
	sig, err := jose.ParseSignedCompact(jws, []jose.SignatureAlgorithm{jose.ES256})
	if err != nil || len(sig.Signatures) != 1 {
		return nil, errSignature
	}
	chains, err := sig.Signatures[0].Protected.Certificates(x509.VerifyOptions{Roots: roots, CurrentTime: now,
		KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}})
	if err != nil || len(chains) == 0 || len(chains[0]) < 3 {
		return nil, errSignature
	}
	leaf, inter := chains[0][0], chains[0][1]
	if !hasExt(leaf, oidAppleLeaf) || !hasExt(inter, oidAppleIntermediate) {
		return nil, errSignature
	}
	payload, err := sig.Verify(leaf.PublicKey)
	if err != nil {
		return nil, errSignature
	}
	return payload, nil
}

func hasExt(c *x509.Certificate, oid asn1.ObjectIdentifier) bool {
	return slices.ContainsFunc(c.Extensions, func(e pkix.Extension) bool { return e.Id.Equal(oid) })
}

// appleNotification is the decoded signedPayload (responseBodyV2DecodedPayload); only what the mapping reads.
type appleNotification struct {
	NotificationType string `json:"notificationType"`
	Subtype          string `json:"subtype"`
	NotificationUUID string `json:"notificationUUID"`
	SignedDate       int64  `json:"signedDate"`
	Data             struct {
		BundleID              string `json:"bundleId"`
		Environment           string `json:"environment"`
		SignedTransactionInfo string `json:"signedTransactionInfo"`
	} `json:"data"`
}

// appleTransaction is the decoded signedTransactionInfo (JWSTransactionDecodedPayload).
type appleTransaction struct {
	OriginalTransactionID string `json:"originalTransactionId"`
	ProductID             string `json:"productId"`
	Type                  string `json:"type"`
	AppAccountToken       string `json:"appAccountToken"`
	Price                 int64  `json:"price"` // milliunits of Currency
	Currency              string `json:"currency"`
	OfferType             int    `json:"offerType"` // 1 introductory offer
	OfferDiscountType     string `json:"offerDiscountType"`
	PurchaseDate          int64  `json:"purchaseDate"`
	ExpiresDate           int64  `json:"expiresDate"`
}

// appleSubscription is the transaction type of auto-renewable subscriptions; other purchases map to nothing.
const appleSubscription = "Auto-Renewable Subscription"

// decodeApple verifies a notification body and its transaction. tx is nil for notifications without one (TEST).
func decodeApple(body []byte, roots *x509.CertPool, now time.Time) (*appleNotification, *appleTransaction, error) {
	var b struct {
		SignedPayload string `json:"signedPayload"`
	}
	if err := json.Unmarshal(body, &b); err != nil || b.SignedPayload == "" {
		return nil, nil, errors.New("body must be {\"signedPayload\": \"<JWS>\"}")
	}
	p, err := verifyApple(b.SignedPayload, roots, now)
	if err != nil {
		return nil, nil, err
	}
	var n appleNotification
	if err := json.Unmarshal(p, &n); err != nil {
		return nil, nil, fmt.Errorf("notification payload: %w", err)
	}
	if n.Data.SignedTransactionInfo == "" {
		return &n, nil, nil
	}
	tp, err := verifyApple(n.Data.SignedTransactionInfo, roots, now)
	if err != nil {
		return nil, nil, err
	}
	var tx appleTransaction
	if err := json.Unmarshal(tp, &tx); err != nil {
		return nil, nil, fmt.Errorf("transaction payload: %w", err)
	}
	return &n, &tx, nil
}

// mapApple returns the subscription event a notification stands for ("" = none) and whether it starts or ends a free
// trial (the trial state, kept per original transaction by the handler, tells a conversion from a renewal):
//
//	SUBSCRIBED                                 trial_started (free-trial introductory offer) or subscription_started
//	DID_RENEW                                  trial_converted after a trial, else subscription_renewed
//	DID_CHANGE_RENEWAL_STATUS AUTO_RENEW_DISABLED  subscription_cancelled (not during a trial: no paid subscription ends)
//	EXPIRED BILLING_RETRY                      subscription_cancelled (involuntary churn: the payment kept failing)
//	REFUND                                     subscription_refunded
//
// Everything else (DID_FAIL_TO_RENEW, GRACE_PERIOD_EXPIRED, EXPIRED of a cancelled subscription, OFFER_REDEEMED, TEST …)
// is no subscription event: a cancellation was counted when auto-renew was turned off.
func mapApple(n *appleNotification, tx *appleTransaction, inTrial bool) (name string, startTrial, endTrial bool) {
	if tx == nil || tx.Type != appleSubscription {
		return "", false, false
	}
	switch n.NotificationType {
	case "SUBSCRIBED":
		if tx.OfferType == 1 && tx.OfferDiscountType == "FREE_TRIAL" {
			return event.TrialStarted, true, false
		}
		return event.SubscriptionStarted, false, false
	case "DID_RENEW":
		if inTrial {
			return event.TrialConverted, false, true
		}
		return event.SubscriptionRenewed, false, false
	case "DID_CHANGE_RENEWAL_STATUS":
		if n.Subtype == "AUTO_RENEW_DISABLED" && !inTrial {
			return event.SubscriptionCancelled, false, false
		}
	case "EXPIRED":
		if n.Subtype == "BILLING_RETRY" && !inTrial {
			return event.SubscriptionCancelled, false, true
		}
		return "", false, true
	case "REFUND":
		return event.SubscriptionRefunded, false, false
	}
	return "", false, false
}

// appleProps are the subscription props of a transaction: plan (product id), interval (from the period the transaction
// covers; none for periods adnek has no interval for, e.g. 6 months) and, for payments and refunds, amount and
// currency (price is in milliunits).
func appleProps(name string, tx *appleTransaction) map[string]string {
	props := map[string]string{event.PropPlan: clip(tx.ProductID, 256)}
	if iv := interval(time.Duration(tx.ExpiresDate-tx.PurchaseDate) * time.Millisecond); iv != "" {
		props[event.PropInterval] = iv
	}
	if paid(name) && tx.Currency != "" {
		props[event.PropAmount] = strconv.FormatFloat(float64(tx.Price)/1000, 'f', -1, 64)
		props[event.PropCurrency] = tx.Currency
	}
	return props
}

// paid reports whether the event carries an amount (docs/tracking/subscriptions.md).
func paid(name string) bool {
	return name == event.SubscriptionStarted || name == event.TrialConverted || name == event.SubscriptionRenewed ||
		name == event.SubscriptionRefunded
}

// interval maps the length of a billing period to the subscription interval; "" when none fits.
func interval(d time.Duration) string {
	const day = 24 * time.Hour
	switch {
	case d <= 0:
		return ""
	case d <= 2*day:
		return "day"
	case d <= 8*day:
		return "week"
	case d >= 27*day && d <= 32*day:
		return "month"
	case d >= 88*day && d <= 93*day:
		return "quarter"
	case d >= 364*day && d <= 367*day:
		return "year"
	}
	return ""
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
