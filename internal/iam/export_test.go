package iam

import "time"

// SetNow replaces the service clock (tests in package iam_test).
func (s *Service) SetNow(now func() time.Time) { s.now = now }
