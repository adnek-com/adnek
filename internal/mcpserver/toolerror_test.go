package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// TestToolError: the one error mapping of the read tools. A visitor-level refusal is denied in the audit (MCPA-6), the
// messages a model can act on pass, a timeout says so, the rest is hidden.
func TestToolError(t *testing.T) {
	ctx := context.Background()
	var d deniedError
	if err := toolError(ctx, "funnel", fmt.Errorf("%w: needs visits:read", semantic.ErrVisitorLevel)); !errors.As(err, &d) {
		t.Errorf("visitor level: %T %v, want a deniedError", err, err)
	}
	for _, err := range []error{fmt.Errorf("%w: bad metric", semantic.ErrInvalidQuery), querylimit.ErrBusy} {
		if got := toolError(ctx, "funnel", err); !errors.Is(got, err) || errors.As(got, &d) {
			t.Errorf("%v: %v", err, got)
		}
	}
	if got := toolError(ctx, "funnel", context.DeadlineExceeded).Error(); got != "query timed out; narrow the date range or add filters" {
		t.Errorf("timeout: %q", got)
	}
	if got := toolError(ctx, "funnel", errors.New("clickhouse: secret detail")).Error(); got != "funnel failed" {
		t.Errorf("internal: %q", got)
	}
}
