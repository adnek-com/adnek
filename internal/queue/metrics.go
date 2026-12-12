package queue

import (
	"context"
	"log/slog"
	"time"

	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Backlog gauges (docs/operations.md "Monitoring"). The stream is a work queue, so its message count is the
// backlog: events accepted by the collector and not yet written to ClickHouse. Every worker reports the same
// stream, so aggregate with max(), not sum().
var (
	streamMsgs = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_stream_messages",
		Help: "Messages in the event stream (accepted, not yet written to ClickHouse).",
	})
	streamBytes = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_stream_bytes",
		Help: "Bytes stored in the event stream. When it reaches adnek_queue_stream_max_bytes the collector rejects events.",
	})
	streamMaxBytesGauge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_stream_max_bytes",
		Help: "Byte limit of the event stream (-1 = none).",
	})
	oldestAge = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_oldest_message_age_seconds",
		Help: "Age of the oldest message in the event stream (0 when empty); messages expire after the stream max age (72h).",
	})
	consumerPending = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_consumer_pending_messages",
		Help: "Messages not yet delivered to the ingest consumer.",
	})
	consumerAckPending = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_consumer_ack_pending_messages",
		Help: "Messages delivered to the ingest consumer and not yet acknowledged (in-flight batches).",
	})
	deadLetterMsgs = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "adnek_queue_dead_letter_messages",
		Help: "Poison messages waiting in the dead-letter stream for replay.",
	})
	backlogPollErrors = promauto.NewCounter(prometheus.CounterOpts{
		Name: "adnek_queue_backlog_poll_errors_total",
		Help: "Failed reads of the stream or consumer state for the backlog gauges (the gauges keep their last value).",
	})
)

// deadLetterStream is the stream poison messages move to (see Consume). Missing on old versions: gauge stays 0.
const deadLetterStream = "ADNEK_DEAD_LETTERS"

// WatchBacklog updates the backlog gauges every interval until ctx is done. It always returns nil: a NATS outage
// shows up in readiness, the gauges keep their last value and adnek_queue_backlog_poll_errors_total counts it.
func WatchBacklog(ctx context.Context, js jetstream.JetStream, durable string, every time.Duration, log *slog.Logger) error {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := pollBacklog(ctx, js, durable, time.Now()); err != nil && ctx.Err() == nil {
			backlogPollErrors.Inc()
			log.Debug("queue backlog poll failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func pollBacklog(ctx context.Context, js jetstream.JetStream, durable string, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	s, err := js.Stream(ctx, StreamName) // fetches the stream info
	if err != nil {
		return err
	}
	info := s.CachedInfo()
	streamMsgs.Set(float64(info.State.Msgs))
	streamBytes.Set(float64(info.State.Bytes))
	streamMaxBytesGauge.Set(float64(info.Config.MaxBytes))
	age := 0.0
	if info.State.Msgs > 0 && !info.State.FirstTime.IsZero() {
		age = max(now.Sub(info.State.FirstTime).Seconds(), 0)
	}
	oldestAge.Set(age)
	if dl, err := js.Stream(ctx, deadLetterStream); err == nil {
		deadLetterMsgs.Set(float64(dl.CachedInfo().State.Msgs))
	}
	c, err := s.Consumer(ctx, durable) // fetches the consumer info; missing until Consume created it
	if err != nil {
		return err
	}
	ci := c.CachedInfo()
	consumerPending.Set(float64(ci.NumPending))
	consumerAckPending.Set(float64(ci.NumAckPending))
	return nil
}
