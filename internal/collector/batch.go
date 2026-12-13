package collector

// Batch errors of POST /api/event: a batch with invalid events is still rejected as a whole (400), but the problem
// body lists every invalid event, so an SDK can drop exactly those and resend the rest (docs/tracking/mobile-apps.md).

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

// invalidEvent is one entry of the problem body's invalid member.
type invalidEvent struct {
	Index  int    `json:"index"`
	Detail string `json:"detail"`
}

// batchError lists the invalid events of a request, in index order.
type batchError []invalidEvent

// Error is the problem detail: the first invalid event ("event 3: …" in a batch).
func (e batchError) Error() string { return e[0].Detail }

// add records event i's error; single events keep the bare message, batch events get "event <i>: " in front.
func (e *batchError) add(i, n int, err error) {
	d := err.Error()
	if n > 1 {
		d = fmt.Sprintf("event %d: %s", i, d)
	}
	*e = append(*e, invalidEvent{Index: i, Detail: d})
}

// orNil returns e as an error, or nil without entries.
func (e batchError) orNil() error {
	if len(e) == 0 {
		return nil
	}
	return e
}

// invalidPayload answers 400 for err; a batchError adds the extension member invalid: [{index, detail}].
func invalidPayload(w http.ResponseWriter, err error) {
	var be batchError
	if !errors.As(err, &be) {
		problem(w, http.StatusBadRequest, "Invalid payload", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(struct {
		Title   string         `json:"title"`
		Detail  string         `json:"detail"`
		Invalid []invalidEvent `json:"invalid"`
	}{"Invalid payload", be.Error(), be})
}

// decodeValid decodes a request body (decode) and validates every event that decoded. The request is rejected as a
// whole if one event is invalid; the batchError lists them all, decoding and validation errors alike. prepare sets the
// request's credential on each decoded event before validation.
func (c *Collector) decodeValid(ctx context.Context, body []byte, prepare func(*payload)) ([]payload, error) {
	ps, err := decode(body)
	var errs batchError
	if err != nil && !errors.As(err, &errs) {
		return ps, err // malformed body or batch size: no event to blame
	}
	bad := map[int]invalidEvent{}
	for _, e := range errs {
		bad[e.Index] = e
	}
	out := batchError{}
	for i := range ps {
		if e, ok := bad[i]; ok {
			out = append(out, e)
			continue
		}
		prepare(&ps[i])
		if err := c.validateOne(ctx, &ps[i]); err != nil {
			out.add(i, len(ps), err)
		}
	}
	return ps, out.orNil()
}
