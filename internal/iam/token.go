package iam

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"hash/crc32"
	"net/netip"
	"strings"
)

// Token prefixes (§6.1). OAuth tokens (adko_, adkr_) are issued and verified by internal/oauth; publishable keys
// (adkw_, public, one site each) are site settings that only the collector accepts (sites.Key).
const (
	PrefixPublishable  = "adkw_"
	PrefixPersonal     = "adkp_"
	PrefixService      = "adks_"
	PrefixOAuthAccess  = "adko_"
	PrefixOAuthRefresh = "adkr_"
	PrefixLegacy       = "adk_"

	base62     = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	tokenBody  = 43 // 43 base62 characters = 256 random bits
	tokenCheck = 6  // base62 CRC-32 of prefix + body
	tokenLen   = 5 + tokenBody + tokenCheck
	legacyLen  = len(PrefixLegacy) + 43 // base64url of 32 bytes
)

// NewToken returns a token "adk{p|s|o|r|w}_<43 base62><6 base62 CRC-32>" (54 characters, §6.2).
func NewToken(prefix string) string {
	var b strings.Builder
	b.WriteString(prefix)
	buf := make([]byte, 64)
	for b.Len() < len(prefix)+tokenBody {
		_, _ = rand.Read(buf)
		for _, c := range buf {
			if c < 248 && b.Len() < len(prefix)+tokenBody { // 248 = 4*62: rejection sampling keeps it uniform
				b.WriteByte(base62[c%62])
			}
		}
	}
	return b.String() + checksum(b.String())
}

func checksum(s string) string {
	v := uint64(crc32.ChecksumIEEE([]byte(s)))
	out := make([]byte, tokenCheck)
	for i := tokenCheck - 1; i >= 0; i-- {
		out[i] = base62[v%62]
		v /= 62
	}
	return string(out)
}

// ParseToken returns the prefix of a well-formed token (new format with a valid checksum, or legacy adk_),
// so typos and random strings are rejected without a DB lookup.
func ParseToken(s string) (prefix string, ok bool) {
	switch {
	case len(s) == tokenLen && (strings.HasPrefix(s, PrefixPersonal) || strings.HasPrefix(s, PrefixService) ||
		strings.HasPrefix(s, PrefixOAuthAccess) || strings.HasPrefix(s, PrefixOAuthRefresh) || strings.HasPrefix(s, PrefixPublishable)):
		for _, c := range s[5:] {
			if !strings.ContainsRune(base62, c) {
				return "", false
			}
		}
		return s[:5], checksum(s[:5+tokenBody]) == s[5+tokenBody:]
	case len(s) == legacyLen && strings.HasPrefix(s, PrefixLegacy):
		for _, c := range s[len(PrefixLegacy):] {
			if !strings.ContainsRune(base62+"-_", c) {
				return "", false
			}
		}
		return PrefixLegacy, true
	}
	return "", false
}

// HashToken is the stored form of a static token: hex SHA-256 (as for the scaffold tokens; 256 random bits need
// no slow hash).
func HashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// IPKey returns the rate-limit key of a client address: the address, IPv6 per /64 (§5.6).
func IPKey(ip netip.Addr) string {
	ip = ip.Unmap()
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

// ipPrefix returns the /24 (IPv4) or /48 (IPv6) shown in the device list; "" for an invalid address.
func ipPrefix(ip netip.Addr) string {
	if !ip.IsValid() {
		return ""
	}
	ip = ip.Unmap()
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	p, _ := ip.Prefix(bits)
	return p.String()
}
