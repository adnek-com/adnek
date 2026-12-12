package semantic

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"time"
)

// Key kinds of the opaque visit and visitor keys.
const (
	keyVisit   = 'v'
	keyVisitor = 'p'
)

// idKeys turns stored visit (session) and visitor ids into opaque, site-bound keys and back.
// A key is one AES block: kind, persistence flag, UTC day, site id, id.
// Keys are deterministic (the same visitor always gets the same key) and reveal nothing without the key.
type idKeys struct{ b cipher.Block }

// newIDKeys derives the AES key from secret (ADNEK_SECRET_KEY); nil secret uses a random key for this process.
func newIDKeys(secret []byte) (*idKeys, error) {
	if secret == nil {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return nil, err
		}
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("adnek visit keys v1"))
	b, err := aes.NewCipher(m.Sum(nil))
	if err != nil {
		return nil, err
	}
	return &idKeys{b: b}, nil
}

// keyRef is what a key carries besides its id.
type keyRef struct {
	ID         uint64
	Day        time.Time // UTC day of the visit start (bounds the events a lookup reads)
	Persistent bool      // visitor keys: the id comes from consent and outlives the day
}

func (k *idKeys) encode(kind byte, siteID uint32, r keyRef) string {
	var p [aes.BlockSize]byte
	p[0] = kind
	if r.Persistent {
		p[1] = 1
	}
	binary.BigEndian.PutUint16(p[2:4], uint16(r.Day.Unix()/86400)) //nolint:gosec // G115: days since 1970 fit 16 bits until 2149
	binary.BigEndian.PutUint32(p[4:8], siteID)
	binary.BigEndian.PutUint64(p[8:16], r.ID)
	var c [aes.BlockSize]byte
	k.b.Encrypt(c[:], p[:])
	return base64.RawURLEncoding.EncodeToString(c[:])
}

// decode reports false for anything that is not a key of this kind and site.
func (k *idKeys) decode(kind byte, siteID uint32, s string) (keyRef, bool) {
	c, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(c) != aes.BlockSize {
		return keyRef{}, false
	}
	var p [aes.BlockSize]byte
	k.b.Decrypt(p[:], c)
	if p[0] != kind || p[1] > 1 || binary.BigEndian.Uint32(p[4:8]) != siteID {
		return keyRef{}, false
	}
	day := time.Unix(int64(binary.BigEndian.Uint16(p[2:4]))*86400, 0).UTC()
	return keyRef{ID: binary.BigEndian.Uint64(p[8:16]), Day: day, Persistent: p[1] == 1}, true
}
