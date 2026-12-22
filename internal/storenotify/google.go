package storenotify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"github.com/adnek-com/adnek/internal/event"
)

// Google Play Real-time developer notifications (https://developer.android.com/google/play/billing/rtdn-reference)
// arrive as Pub/Sub push messages. The push subscription signs each request with a Google OIDC token
// (Authorization: Bearer <JWT>): issuer accounts.google.com, audience the push endpoint URL (Pub/Sub's default
// audience), email the subscription's service account.

// GoogleCertsURL is the JWKS of Google's OIDC tokens.
const GoogleCertsURL = "https://www.googleapis.com/oauth2/v3/certs"

// googleKeys is the production key set; built on first use (it fetches lazily and caches by key id).
func googleKeys() oidc.KeySet { return oidc.NewRemoteKeySet(context.Background(), GoogleCertsURL) }

// verifyGoogle checks the push request's OIDC token for audience aud and the service account email and returns nil
// when it holds. An empty account refuses every token: anyone can mint a Google ID token for any audience, so the
// account is what ties the token to the app's own push subscription.
func verifyGoogle(ctx context.Context, keys oidc.KeySet, authz, aud, account string, now time.Time) error {
	tok, ok := strings.CutPrefix(authz, "Bearer ")
	if !ok || tok == "" || account == "" {
		return errSignature
	}
	v := oidc.NewVerifier("https://accounts.google.com", keys, &oidc.Config{ClientID: aud, SkipIssuerCheck: true,
		Now: func() time.Time { return now }})
	id, err := v.Verify(ctx, tok)
	if err != nil || id.Issuer != "https://accounts.google.com" && id.Issuer != "accounts.google.com" {
		return errSignature
	}
	var c struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if err := id.Claims(&c); err != nil || !c.Verified || !strings.EqualFold(c.Email, account) {
		return errSignature
	}
	return nil
}

// googlePush is a Pub/Sub push body.
type googlePush struct {
	Message struct {
		Data      string `json:"data"`
		MessageID string `json:"messageId"`
	} `json:"message"`
}

// googleNotification is the decoded message data (DeveloperNotification); only what the mapping reads.
type googleNotification struct {
	PackageName     string `json:"packageName"`
	EventTimeMillis string `json:"eventTimeMillis"`
	Subscription    *struct {
		NotificationType int    `json:"notificationType"`
		SubscriptionID   string `json:"subscriptionId"`
	} `json:"subscriptionNotification"`
	Test *struct{} `json:"testNotification"`
}

// decodeGoogle decodes a push body: the Pub/Sub message id and the notification.
func decodeGoogle(body []byte) (string, *googleNotification, error) {
	var p googlePush
	if err := json.Unmarshal(body, &p); err != nil || p.Message.MessageID == "" {
		return "", nil, errors.New("body must be a Pub/Sub push message")
	}
	data, err := base64.StdEncoding.DecodeString(p.Message.Data)
	if err != nil {
		return "", nil, errors.New("message data must be base64")
	}
	var n googleNotification
	if err := json.Unmarshal(data, &n); err != nil {
		return "", nil, fmt.Errorf("notification: %w", err)
	}
	return p.Message.MessageID, &n, nil
}

// eventTime is the notification's time; zero when missing or malformed.
func (n *googleNotification) eventTime() time.Time {
	ms, err := strconv.ParseInt(n.EventTimeMillis, 10, 64)
	if err != nil || ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// mapGoogle returns the subscription event of a notification ("" = none). The notification carries only a purchase
// token: no amount, no trial flag and no account id (those need the Play Developer API), so a purchase is always a
// paid start, and nothing carries revenue.
//
//	SUBSCRIPTION_PURCHASED (4)                           subscription_started
//	SUBSCRIPTION_RENEWED (2), SUBSCRIPTION_RECOVERED (1)  subscription_renewed
//	SUBSCRIPTION_CANCELED (3)                            subscription_cancelled
//	SUBSCRIPTION_REVOKED (12)                            subscription_refunded
func mapGoogle(n *googleNotification) string {
	if n.Subscription == nil {
		return ""
	}
	switch n.Subscription.NotificationType {
	case 4:
		return event.SubscriptionStarted
	case 1, 2:
		return event.SubscriptionRenewed
	case 3:
		return event.SubscriptionCancelled
	case 12:
		return event.SubscriptionRefunded
	}
	return ""
}
