package sites

import (
	"errors"
	"time"
)

// StoreEndpoint is the notification endpoint of an app for one store (internal/storenotify,
// docs/tracking/mobile-apps.md "Store notifications"): App Store Server Notifications (apple) or Google Play real-time
// developer notifications (google). Its URL carries a secret token, of which only the SHA-256 is stored.
type StoreEndpoint struct {
	OrgID          uint32     `json:"-"`
	SiteID         uint32     `json:"-"`
	Store          string     `json:"store" enum:"apple,google" doc:"apple: App Store Server Notifications V2; google: Google Play real-time developer notifications (Pub/Sub push)."`
	Enabled        bool       `json:"enabled" doc:"Notifications are processed; a turned-off endpoint answers 404."`
	ServiceAccount string     `json:"service_account" doc:"google: the service account of the Pub/Sub push subscription; the push token's email must match it. Empty (endpoints saved before it was required): every notification is refused until it is set."`
	CreatedAt      time.Time  `json:"created_at"`
	LastReceivedAt *time.Time `json:"last_received_at" doc:"The last verified notification (also tests and sandbox ones); null before the first."`
	Hash           string     `json:"-"`
}

// Stores with notification endpoints.
const (
	StoreApple  = "apple"
	StoreGoogle = "google"
)

// ErrStoreEndpointNotFound means the app has no endpoint for the store, or no endpoint has the token.
var ErrStoreEndpointNotFound = errors.New("store endpoint not found")
