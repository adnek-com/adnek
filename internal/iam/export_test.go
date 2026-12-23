package iam

import (
	"crypto/sha256"
	"strconv"
	"time"
)

// SetNow replaces the service clock (tests in package iam_test).
func (s *Service) SetNow(now func() time.Time) { s.now = now }

// SolvePoW returns the pow answering e (the hashcash the web client computes in a worker).
func SolvePoW(e *PoWRequiredError) string {
	for i := 0; ; i++ {
		pow := e.Challenge + ":" + strconv.Itoa(i)
		if leadingZeros(sha256.Sum256([]byte(pow)), e.Bits) {
			return pow
		}
	}
}
