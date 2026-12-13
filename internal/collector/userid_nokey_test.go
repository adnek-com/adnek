package collector

import (
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	dto "github.com/prometheus/client_model/go"

	"github.com/adnek-com/adnek/internal/sites"
)

// Without ADNEK_SECRET_KEY the event is kept, its user id dropped and counted (reason user_id_no_key).
func TestUserIDWithoutKeyCounted(t *testing.T) {
	h := newHarness(t)
	h.mux = http.NewServeMux()
	priv := sites.DefaultPrivacy()
	priv.UserIDEnabled = true
	New(Options{
		Sites: fakeSites{5: {ID: 5, OrgID: 9, Domain: "shop.de", Privacy: &priv}},
		Salts: h.salts, Publisher: h.pub, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return h.now },
	}).Routes(h.mux)
	dropped := func() float64 {
		var m dto.Metric
		_ = droppedTotal.WithLabelValues(srcAdnek, "user_id_no_key").Write(&m)
		return m.GetCounter().GetValue()
	}
	before := dropped()
	const ev = `{"site":5,"type":"pageview","url":"https://shop.de/","consent":true,"vid":"0123456789abcdef"`
	for _, body := range []string{ev + `,"uid":"alice"}`, ev + `}`, `{"site":5,"type":"pageview","url":"https://shop.de/","uid":"alice"}`} {
		if rec := h.do(http.MethodPost, body, nil); rec.Code != http.StatusAccepted {
			t.Fatalf("status %d for %s", rec.Code, body)
		}
		if got := h.last(); got.UserID != "" {
			t.Errorf("user id = %q, want none without a key", got.UserID)
		}
	}
	if got := dropped() - before; got != 1 { // only the consented event with a uid
		t.Errorf("user_id_no_key = %v, want 1", got)
	}
}
