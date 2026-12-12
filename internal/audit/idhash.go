package audit

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
)

// IDHasher pseudonymises visitor, user and order ids for audit rows: HMAC-SHA256(org audit key, id),
// the org audit key being HMAC-SHA256(ADNEK_SECRET_KEY, label || org id). The same id of the same org always gives
// the same value, so a GDPR request can find its audit rows without the log ever holding the id itself.
type IDHasher struct{ secret []byte }

// NewIDHasher returns a hasher keyed by secret (ADNEK_SECRET_KEY); nil uses a random key for this process, so values
// are not comparable across restarts.
func NewIDHasher(secret []byte) (*IDHasher, error) {
	if secret == nil {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}
	return &IDHasher{secret: secret}, nil
}

// Hash returns the hex HMAC of id under orgID's audit key.
func (h *IDHasher) Hash(orgID uint32, id string) string {
	k := hmac.New(sha256.New, h.secret)
	k.Write([]byte("adnek audit id v1"))
	k.Write(binary.BigEndian.AppendUint32(nil, orgID))
	m := hmac.New(sha256.New, k.Sum(nil))
	m.Write([]byte(id))
	return hex.EncodeToString(m.Sum(nil))
}
