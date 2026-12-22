package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// ProbeHeader carries the tracking host check's proof that the request comes from this adnek instance; /healthz
// sends the adnek-Instance header only to such requests, so the header cannot link a first-party tracking host to
// the instance behind it.
const ProbeHeader = "adnek-Probe"

// probeMaxAge bounds clock skew between replicas and the lifetime of a probe value.
const probeMaxAge = 5 * time.Minute

// InstanceProbe returns a ProbeHeader value signed with key (derived from ADNEK_SECRET_KEY, the same on every
// replica).
func InstanceProbe(key []byte, now time.Time) string {
	ts := strconv.FormatInt(now.Unix(), 10)
	return ts + "." + probeMAC(key, ts)
}

// ValidInstanceProbe reports whether v is an InstanceProbe value of key made within probeMaxAge of now.
func ValidInstanceProbe(key []byte, v string, now time.Time) bool {
	ts, mac, ok := strings.Cut(v, ".")
	t, err := strconv.ParseInt(ts, 10, 64)
	if !ok || err != nil || now.Sub(time.Unix(t, 0)).Abs() > probeMaxAge {
		return false
	}
	return hmac.Equal([]byte(mac), []byte(probeMAC(key, ts)))
}

func probeMAC(key []byte, ts string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("adnek instance probe v1:" + ts))
	return hex.EncodeToString(m.Sum(nil))
}
