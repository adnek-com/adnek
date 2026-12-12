package sites

import (
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Segment visibilities.
const (
	SegmentPrivate = "private" // only the creator sees it
	SegmentOrg     = "org"     // everyone who can read the site (or, for all-sites segments, the org)
)

// Segment limits (mirrored by CHECK constraints in the segments table).
const (
	MaxSegmentName        = 100
	MaxSegmentDescription = 500
	MaxSegmentFilter      = 4000
)

var (
	// ErrSegmentNotFound means the segment does not exist in the org (or the caller cannot see it).
	ErrSegmentNotFound = errors.New("segment not found")
	// ErrSegmentExists means a segment with that name already exists in the same visibility scope.
	ErrSegmentExists = errors.New("a segment with this name already exists")
	// ErrInvalidSegment wraps every Segment.Validate error.
	ErrInvalidSegment = errors.New("invalid segment")
)

// Owner is the creator of a segment: a user or a service account (exactly one id is set).
type Owner struct {
	UserID           int64
	ServiceAccountID int64
}

// Segment is a saved filter in the Matomo segment syntax of the URL `f` param. It is applied at query time,
// so it covers the whole history (retroactive).
type Segment struct {
	ID          int64     `json:"id"`
	OrgID       uint32    `json:"-"`
	SiteID      *uint32   `json:"site_id" doc:"The site the segment belongs to; null = every site of the organization."`
	Name        string    `json:"name" doc:"Display name (1-100 characters)."`
	Description string    `json:"description" doc:"Optional note (max 500 characters)."`
	Filter      string    `json:"filter" doc:"Matomo segment syntax, the same string as the web UI's f URL parameter, e.g. country==DE,country==AT;device_type==mobile."`
	Visibility  string    `json:"visibility" enum:"private,org" doc:"private: only the creator sees it; org: everyone who can read the site."`
	Owner       Owner     `json:"-"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Validate trims Name and Description in place and checks the stored fields; the filter syntax is checked
// by the semantic layer. Errors wrap ErrInvalidSegment.
func (s *Segment) Validate() error {
	s.Name = strings.TrimSpace(s.Name)
	s.Description = strings.TrimSpace(s.Description)
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidSegment, fmt.Sprintf(format, a...))
	}
	switch {
	case s.Name == "" || utf8.RuneCountInString(s.Name) > MaxSegmentName:
		return bad("name must be 1-%d characters", MaxSegmentName)
	case utf8.RuneCountInString(s.Description) > MaxSegmentDescription:
		return bad("description must be at most %d characters", MaxSegmentDescription)
	case s.Filter == "" || utf8.RuneCountInString(s.Filter) > MaxSegmentFilter:
		return bad("filter must be 1-%d characters", MaxSegmentFilter)
	case s.Visibility != SegmentPrivate && s.Visibility != SegmentOrg:
		return bad("visibility must be private or org")
	}
	return nil
}

// OwnedBy reports whether o created the segment.
func (s Segment) OwnedBy(o Owner) bool {
	return (o.UserID != 0 && s.Owner.UserID == o.UserID) ||
		(o.ServiceAccountID != 0 && s.Owner.ServiceAccountID == o.ServiceAccountID)
}
