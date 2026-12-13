package collector

// Idempotent events (docs/tracking/mobile-apps.md): a client event id (eid, a random UUID v4 per event, kept with the
// event in the SDK's queue) makes a retried request publish the same event ids, so JetStream drops the copies within
// its duplicate window. Later copies carry event.Raw.ClientEID, and ingest drops them when their id is stored already.

import (
	"crypto/sha256"
	"encoding/binary"

	"github.com/google/uuid"
)

// eventIDSpace namespaces the event ids derived from client event ids (a fixed random UUID).
var eventIDSpace = uuid.MustParse("6f1f3c52-9a4e-4b8e-8d0e-2a7b1c5d9e30")

// clientEventID derives the event id of a client event id eid (canonical UUID v4): a name-based UUID over org, site and
// eid, so equal client ids of different sites or organizations never collide and the stored id is not the client's.
func clientEventID(orgID, siteID uint32, eid string) (uuid.UUID, bool) {
	u, err := uuid.Parse(eid)
	if err != nil || len(eid) != 36 || u.Version() != 4 {
		return uuid.UUID{}, false
	}
	name := binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(nil, orgID), siteID)
	return uuid.NewHash(sha256.New(), eventIDSpace, append(name, u[:]...), 8), true
}

// eventIDOf is the event id of the i-th event of a request: from its client event id when valid, else eventID.
func eventIDOf(reqKey []byte, i int, orgID uint32, p payload) uuid.UUID {
	if id, ok := clientEventID(orgID, p.Site, p.EID); ok {
		return id
	}
	return eventID(reqKey, i)
}
