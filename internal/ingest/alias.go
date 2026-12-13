package ingest

import (
	"context"
	"fmt"
	"strconv"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

// adopt continues the cookieless visit a consented event names in session.AliasProp (collector/alias.go) under the
// event's visitor id, and removes the prop so it is never enriched or stored. Without the prop it does nothing.
func (w *Worker) adopt(ctx context.Context, r event.Raw) error {
	v, ok := r.Props[session.AliasProp]
	if !ok {
		return nil
	}
	delete(r.Props, session.AliasProp)
	from, err := strconv.ParseUint(v, 16, 64)
	if err != nil || from == r.VisitorID {
		return nil
	}
	if err := w.s.Adopt(ctx, r.SiteID, from, r.VisitorID, r.Timestamp); err != nil {
		return fmt.Errorf("adopt session: %w", err)
	}
	return nil
}
