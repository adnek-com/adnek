// Package privacy holds pseudonymisation helpers shared by ingest (user ids) and the GDPR tools.
package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// UserIDHash pseudonymises a user id sent by a website (adnek('setUserId', …)): hex HMAC-SHA256 under key
// (ADNEK_SECRET_KEY) over the site id and the raw id. The raw id is never stored; the same id on the same site
// always gives the same value, so the GDPR tools can find a user's data by hashing the id they are given.
// Different sites give different values, so ids cannot be joined across sites.
func UserIDHash(key []byte, siteID int64, raw string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek user id v1"))
	m.Write(binary.BigEndian.AppendUint64(nil, uint64(siteID))) //nolint:gosec // G115: bit pattern for hashing, sign does not matter
	m.Write([]byte(raw))
	return hex.EncodeToString(m.Sum(nil))
}

// GroupUserIDHash is UserIDHash for a site in a former site group (before 0.1.0) that shared user ids: keyed
// by the group, so the same id gives the same value on every member. Its own domain string keeps group values apart
// from site values, even where a group id equals a site id.
func GroupUserIDHash(key []byte, groupID int64, raw string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek user id group v1"))
	m.Write(binary.BigEndian.AppendUint64(nil, uint64(groupID))) //nolint:gosec // G115: bit pattern for hashing, sign does not matter
	m.Write([]byte(raw))
	return hex.EncodeToString(m.Sum(nil))
}

// OrgUserIDHash is UserIDHash for a website or app included in its organization's cross-site visitors with user-id
// sharing on: keyed by the org, so the same id gives the same value on every included site. Its own domain string
// keeps org values apart from site and (former) site group values, even where the ids are equal.
func OrgUserIDHash(key []byte, orgID int64, raw string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek user id org v1"))
	m.Write(binary.BigEndian.AppendUint64(nil, uint64(orgID))) //nolint:gosec // G115: bit pattern for hashing, sign does not matter
	m.Write([]byte(raw))
	return hex.EncodeToString(m.Sum(nil))
}
