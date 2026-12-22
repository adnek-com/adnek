package queue

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"

	"github.com/adnek-com/adnek/internal/event"
)

func gaugeValue(t *testing.T, g prometheus.Gauge) float64 {
	t.Helper()
	var m dto.Metric
	if err := g.Write(&m); err != nil {
		t.Fatal(err)
	}
	return m.GetGauge().GetValue()
}

func TestPollBacklog(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	inproc, shutdown, err := StartEmbedded(t.TempDir(), log)
	if err != nil {
		t.Fatal(err)
	}
	defer shutdown()
	nc, js, err := Connect("", log, inproc)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := EnsureStream(ctx, js, 1, time.Hour, DefaultMaxBytes, log); err != nil {
		t.Fatal(err)
	}
	// No consumer yet: the stream gauges are set, the consumer read fails.
	if err := pollBacklog(ctx, js, "backlog-test", time.Now()); err == nil {
		t.Fatal("want an error for the missing consumer")
	}
	pub := NewPublisher(js)
	for range 3 {
		if err := pub.Publish(ctx, event.Raw{EventID: uuid.New(), SiteID: 1, Type: event.TypePageview, URL: "https://a.example/"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := js.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{Durable: "backlog-test", AckPolicy: jetstream.AckExplicitPolicy}); err != nil {
		t.Fatal(err)
	}
	if err := pollBacklog(ctx, js, "backlog-test", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		g    prometheus.Gauge
		want func(float64) bool
	}{
		{"messages", streamMsgs, func(v float64) bool { return v == 3 }},
		{"bytes", streamBytes, func(v float64) bool { return v > 0 }},
		{"max bytes", streamMaxBytesGauge, func(v float64) bool { return v == DefaultMaxBytes }},
		{"oldest age", oldestAge, func(v float64) bool { return v >= 59 && v < 120 }},
		{"pending", consumerPending, func(v float64) bool { return v == 3 }},
		{"ack pending", consumerAckPending, func(v float64) bool { return v == 0 }},
	} {
		if v := gaugeValue(t, c.g); !c.want(v) {
			t.Errorf("%s = %v", c.name, v)
		}
	}
}
