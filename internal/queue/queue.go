// Package queue moves raw events from the collector to the ingest workers through NATS JetStream.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/adnek-com/adnek/internal/clip"
	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/safe"
)

// Stream layout: one stream, one subject per site (adnek.events.<siteID>).
const (
	StreamName    = "ADNEK_EVENTS"
	SubjectPrefix = "adnek.events"
)

const (
	ackWait        = 60 * time.Second
	handlerTimeout = ackWait - 10*time.Second
)

// finalSettle bounds how long a handler or commit runs on after shutdown began; the Helm chart's
// terminationGracePeriodSeconds formula includes it.
var finalSettle = 10 * time.Second

// fetchMaxBytes bounds a fetched batch by size as well as by count: session recording parts are large, and a full
// batch of them (two in flight) would otherwise hold hundreds of MB in the worker. Above any single message size.
var fetchMaxBytes = 32 << 20

// maxDeliver is how often a message may fail in batches before it is handled alone (see Consume).
var maxDeliver uint64 = 5

// suspectRuns is how many runs one fetch spends on its suspects at most; the rest are nak'ed with backoff (see Consume).
var suspectRuns = 32

var poisonTotal = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_queue_poison_total",
	Help: "Poison messages moved to the dead-letter stream: they failed alone, repeatedly, while other batches succeeded.",
})

// StartEmbedded runs an in-process NATS server with JetStream (file store in dataDir). It opens no network port:
// connect is the option for Connect that dials it in-process, so no other process can read or publish events.
// shutdown stops it and waits until it is down.
// The streams' own limits (see MaxBytes, sized from the free disk space) bound the store, so the server's
// reservation check is off: by default it grants 75% of the free space, which a backlog on disk shrinks at the
// next start below the limits of the existing streams, and updating them then fails.
func StartEmbedded(dataDir string, log *slog.Logger) (connect nats.Option, shutdown func(), err error) {
	s, err := server.NewServer(&server.Options{
		ServerName:        "adnek-embedded",
		DontListen:        true,
		JetStream:         true,
		JetStreamMaxStore: math.MaxInt64,
		StoreDir:          dataDir,
		NoSigs:            true,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("create embedded nats: %w", err)
	}
	s.SetLoggerV2(natsLogger{log}, false, false, false)
	go s.Start()
	if !s.ReadyForConnections(10 * time.Second) {
		s.Shutdown()
		return nil, nil, errors.New("embedded nats not ready within 10s")
	}
	return nats.InProcessServer(s), func() { s.Shutdown(); s.WaitForShutdown() }, nil
}

// natsLogger adapts slog to the nats-server logger. Notices (startup banner) go to debug.
type natsLogger struct{ l *slog.Logger }

func (n natsLogger) Noticef(f string, v ...any) { n.l.Debug("nats: " + fmt.Sprintf(f, v...)) }
func (n natsLogger) Warnf(f string, v ...any)   { n.l.Warn("nats: " + fmt.Sprintf(f, v...)) }
func (n natsLogger) Fatalf(f string, v ...any)  { n.l.Error("nats fatal: " + fmt.Sprintf(f, v...)) }
func (n natsLogger) Errorf(f string, v ...any)  { n.l.Error("nats: " + fmt.Sprintf(f, v...)) }
func (n natsLogger) Debugf(string, ...any)      {}
func (n natsLogger) Tracef(string, ...any)      {}

// Connect dials NATS at url (or the embedded server, with the option StartEmbedded returns), reconnecting forever
// after the initial connection, and returns a JetStream context.
func Connect(url string, log *slog.Logger, opts ...nats.Option) (*nats.Conn, jetstream.JetStream, error) {
	nc, err := nats.Connect(url, append([]nats.Option{
		nats.Name("adnek"),
		nats.MaxReconnects(-1),
		nats.DisconnectErrHandler(func(_ *nats.Conn, err error) { log.Warn("nats disconnected", "err", err) }),
		nats.ReconnectHandler(func(*nats.Conn) { log.Info("nats reconnected") }),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { log.Error("nats async error", "err", err) }),
	}, opts...)...)
	if err != nil {
		return nil, nil, fmt.Errorf("connect nats: %w", err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return nil, nil, fmt.Errorf("jetstream: %w", err)
	}
	return nc, js, nil
}

// duplicateWindow is how long JetStream remembers message ids. Event ids are made by the collector per
// request, so only the client's own publish retries (seconds) can repeat one; the server keeps every id of
// the window in memory (about 150 MB at 10k events/s for the NATS default of 2 minutes).
const duplicateWindow = 30 * time.Second

// EnsureStream creates or updates the event stream as a work queue: a message is deleted as soon as the
// worker acks it, so the stream holds only the backlog. maxAge (0 = no limit) and maxBytes (see MaxBytes) bound an
// unconsumed backlog: older messages expire, and a full stream rejects new ones. A limit below what a stream
// already holds is not applied (keepLimit).
// The stream is a buffer, not an archive: processed events cannot be replayed from it (re-derive them from
// ClickHouse instead). A stream created by an older version with limits retention is migrated by
// migrateRetention once it is drained.
func EnsureStream(ctx context.Context, js jetstream.JetStream, replicas int, maxAge time.Duration, maxBytes int64, log *slog.Logger) error {
	limit, err := keepLimit(ctx, js, StreamName, maxBytes, log)
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", StreamName, err)
	}
	cfg := jetstream.StreamConfig{
		Name:       StreamName,
		Subjects:   []string{SubjectPrefix + ".>"},
		Retention:  jetstream.WorkQueuePolicy,
		Storage:    jetstream.FileStorage,
		Replicas:   replicas,
		Duplicates: duplicateWindow,
		MaxAge:     maxAge,
		MaxBytes:   limit,
		Discard:    jetstream.DiscardNew,
	}
	old, err := migrateRetention(ctx, js, cfg, log)
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", StreamName, err)
	}
	if old != nil { // not drained yet: keep the old stream as it is (its limits drop the oldest messages)
		_, err = js.UpdateStream(ctx, *old)
	} else {
		_, err = js.CreateOrUpdateStream(ctx, cfg)
	}
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", StreamName, err)
	}
	return ensureDeadLetters(ctx, js, replicas, deadLetterBytes(maxBytes), log)
}

// Retention migration: NATS cannot change a stream's retention policy in place. A stream with another
// policy (limits retention, 72 h, before work-queue retention) is deleted and re-created, but only once
// every message in it is acked by all its consumers, so nothing that was accepted but not yet written is lost.
// While checking, the old stream's subjects are moved aside, so no publish can land in it between the final
// check and the delete (a publish in that window of milliseconds fails and the collector reports an error).
const (
	migrateAttempts = 3
	migrateRetry    = 500 * time.Millisecond
	pausedSubjects  = "adnek.paused.>"
)

// migrateRetention returns the old config when the stream has another retention policy and still holds
// unacked messages (the caller keeps it unchanged; the next start tries again), or nil when the stream is absent,
// already has the wanted policy or was deleted for re-creation.
// ponytail: a worker that is always mid-batch (sustained high load) keeps the stream from looking drained;
// it then migrates at a start during quieter traffic, or after scaling collectors to zero for a moment.
func migrateRetention(ctx context.Context, js jetstream.JetStream, want jetstream.StreamConfig, log *slog.Logger) (*jetstream.StreamConfig, error) {
	s, err := js.Stream(ctx, want.Name)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	old := s.CachedInfo().Config
	if old.Retention == want.Retention {
		return nil, nil
	}
	old.Subjects = want.Subjects // also resumes a stream left paused by a crash mid-migration
	for attempt := 1; attempt <= migrateAttempts; attempt++ {
		if attempt > 1 {
			sleep(ctx, migrateRetry)
		}
		if ok, err := drained(ctx, s); err != nil || !ok {
			if err != nil {
				return nil, err
			}
			continue
		}
		paused := old
		paused.Subjects = []string{pausedSubjects}
		if _, err := js.UpdateStream(ctx, paused); err != nil {
			return nil, fmt.Errorf("pause stream for retention change: %w", err)
		}
		ok, err := drained(ctx, s)
		if err == nil && ok {
			if err := js.DeleteStream(ctx, want.Name); err != nil {
				return nil, fmt.Errorf("delete drained stream: %w", err)
			}
			log.Info("event stream re-created with work-queue retention", "stream", want.Name)
			return nil, nil
		}
		if _, uerr := js.UpdateStream(ctx, old); uerr != nil {
			return nil, fmt.Errorf("resume stream after retention check: %w (check: %w)", uerr, err)
		}
		if err != nil {
			return nil, err
		}
	}
	log.Warn("event stream still uses its old retention: it holds unacked messages; retrying at the next start",
		"stream", want.Name, "retention", old.Retention.String())
	return &old, nil
}

// drained reports whether every message in s is acked: the stream is empty, or it has consumers and none
// of them has undelivered or unacked messages. A stream with messages and no consumer is not drained.
func drained(ctx context.Context, s jetstream.Stream) (bool, error) {
	info, err := s.Info(ctx)
	if err != nil {
		return false, err
	}
	if info.State.Msgs == 0 {
		return true, nil
	}
	l := s.ListConsumers(ctx)
	n, busy := 0, false
	for c := range l.Info() { // read to the end: the lister goroutine blocks otherwise
		n++
		busy = busy || c.NumPending > 0 || c.NumAckPending > 0
	}
	if err := l.Err(); err != nil {
		return false, err
	}
	return n > 0 && !busy, nil
}

// Publisher publishes raw events to JetStream.
type Publisher struct{ js jetstream.JetStream }

// NewPublisher returns a Publisher using js.
func NewPublisher(js jetstream.JetStream) *Publisher { return &Publisher{js: js} }

// Publish stores ev durably. The event id is the JetStream message id, so retries within
// the duplicate window are deduplicated by the server.
func (p *Publisher) Publish(ctx context.Context, ev event.Raw) error {
	data, err := json.Marshal(ev)
	if err != nil {
		return fmt.Errorf("encode event: %w", err)
	}
	subject := SubjectPrefix + "." + strconv.FormatUint(uint64(ev.SiteID), 10)
	if _, err := p.js.Publish(ctx, subject, data, jetstream.WithMsgID(ev.EventID.String())); err != nil {
		return fmt.Errorf("publish event: %w", err)
	}
	return nil
}

// Handler processes one batch in two steps. The handler itself runs for one batch at a time in delivery
// order (e.g. session assignment); the commit it returns (e.g. the INSERT) runs while the next batch is
// fetched and handled. Commits run one at a time in order, and a batch is acked after its commit.
// An error from either step redelivers the whole batch later.
type Handler func(ctx context.Context, batch []event.Raw) (commit func(context.Context) error, err error)

// inflight is a batch whose commit is running.
type inflight struct {
	msgs []jetstream.Msg
	done chan error
}

// Consume pulls batches from a durable consumer and passes them to h until ctx is done (then returns nil).
// A successful batch is acked; a failed one is nak'ed with exponential backoff; undecodable messages are terminated.
// A message delivered more than maxDeliver times is a suspect. After an outage most suspects are fine, so while
// commits succeed the suspects of a fetch are first tried together; a failing group is bisected (synchronously), so
// one bad suspect no longer drags the events batched with it. While commits fail, one suspect is tried and the rest
// are nak'ed. One that keeps failing alone while the commits around it succeed (more than aloneTries times, minutes
// apart by the backoff) is a poison message: it moves to the dead-letter stream (deadLetter, adnek_queue_poison_total)
// and is replayed at the next start of a worker (ReplayDeadLetters), so an event that only met intermittent errors is
// never lost. While commits fail (outage) it is nak'ed like any other.
// A panic in h or a commit fails its batch like an error (safe.Call), so a poison message cannot crash the worker.
// On shutdown a running handler or commit is cancelled finalSettle after ctx; the in-flight batch is finished within
// that budget so it is not needlessly redelivered.
// Fetching and handling batch N+1 overlaps the commit of batch N (MaxAckPending holds two batches).
func Consume(ctx context.Context, js jetstream.JetStream, durable string, batchSize int, maxWait time.Duration, h Handler, log *slog.Logger) error {
	if batchSize <= 0 || maxWait <= 0 {
		return errors.New("consume: batchSize and maxWait must be > 0")
	}
	newConsumer := func() (jetstream.Consumer, error) {
		c, err := js.CreateOrUpdateConsumer(ctx, StreamName, jetstream.ConsumerConfig{
			Durable:       durable,
			AckPolicy:     jetstream.AckExplicitPolicy,
			AckWait:       ackWait,
			MaxAckPending: max(batchSize*2, 1000),
			FilterSubject: SubjectPrefix + ".>",
		})
		if err != nil {
			return nil, fmt.Errorf("create consumer %s: %w", durable, err)
		}
		return c, nil
	}
	cons, err := newConsumer()
	if err != nil {
		if ctx.Err() != nil {
			return nil // shut down while creating the consumer
		}
		return err
	}
	fail := func(msgs []jetstream.Msg, err error) {
		log.Error("batch failed, redelivering", "consumer", durable, "events", len(msgs), "err", err)
		for _, m := range msgs {
			_ = m.NakWithDelay(retryDelay(m))
		}
	}
	healthy := false // the last commit succeeded
	// finish acks or naks p's messages after its commit returned err.
	finish := func(p *inflight, err error) {
		healthy = err == nil
		if err != nil {
			fail(p.msgs, err)
			return
		}
		for _, m := range p.msgs {
			if err := m.Ack(); err != nil {
				log.Warn("ack failed (message will be redelivered)", "err", err)
			}
		}
	}
	// settle waits for p's commit (nil: nothing in flight) and finishes it.
	settle := func(p *inflight) {
		if p != nil {
			finish(p, <-p.done)
		}
	}
	// Handlers and commits outlive ctx by at most finalSettle: on shutdown a running one gets that long to finish.
	// Read once, so a consumer that is still stopping keeps the value it started with.
	grace := finalSettle
	work, stopWork := context.WithCancel(context.WithoutCancel(ctx))
	defer stopWork()
	defer context.AfterFunc(ctx, func() { time.AfterFunc(grace, stopWork) })()
	var prev *inflight
	// Stream sequence -> times the suspect failed alone. Counts are per process: with n workers a poison message may
	// take up to n times as many fetches to reach the dead letters, each costing about 2*log2(suspects) runs.
	failedAlone := map[uint64]uint64{}
	// isolate handles the suspects of one fetch (see Consume). While commits succeed they run as one group; a failing
	// group is halved and each half run as a group, so one poison message among n suspects is isolated in about
	// 2*log2(n) runs and the others are written in this fetch. After a suspect failed alone, or while commits fail,
	// the next run is a single suspect; if that fails too it is an outage and the rest are nak'ed. A fetch runs at
	// most suspectRuns times; what is left is nak'ed with backoff.
	isolate := func(ms []jetstream.Msg, evs []event.Raw) {
		type group struct {
			ms  []jetstream.Msg
			evs []event.Raw
		}
		todo := []group{{ms, evs}}
		nakRest := func() {
			for _, g := range todo {
				for _, m := range g.ms {
					_ = m.NakWithDelay(retryDelay(m))
				}
			}
		}
		ok := healthy // ok: a group may run; else the next run is one suspect alone
		for runs := 0; len(todo) > 0; runs++ {
			if ctx.Err() != nil || runs >= suspectRuns {
				nakRest()
				return
			}
			g := todo[0]
			todo = todo[1:]
			if !ok && len(g.ms) > 1 {
				todo = append([]group{{g.ms[1:], g.evs[1:]}}, todo...)
				g = group{g.ms[:1], g.evs[:1]}
			}
			err := run(work, h, g.evs)
			if err == nil {
				healthy, ok = true, true
				for _, m := range g.ms {
					delete(failedAlone, streamSeq(m))
					_ = m.Ack()
				}
				continue
			}
			if n := len(g.ms); n > 1 {
				todo = append([]group{{g.ms[:n/2], g.evs[:n/2]}, {g.ms[n/2:], g.evs[n/2:]}}, todo...)
				continue
			}
			m, seq := g.ms[0], streamSeq(g.ms[0])
			if len(failedAlone) >= 10000 { // ponytail: forget all counts rather than track handled messages
				clear(failedAlone)
			}
			failedAlone[seq]++
			switch {
			case healthy && failedAlone[seq] > aloneTries:
				delete(failedAlone, seq)
				log.Error("moving poison message to the dead letters: it fails alone while other batches succeed",
					"consumer", durable, "subject", m.Subject(), "event_id", g.evs[0].EventID, "err", err)
				if derr := deadLetter(ctx, js, m, err); derr != nil {
					fail(g.ms, fmt.Errorf("%w (dead letter: %w)", err, derr))
					continue
				}
				poisonTotal.Inc()
				_ = m.Term()
			case ok:
				ok = false // poison or the start of an outage: the next run tells
				fail(g.ms, err)
			default: // two suspects in a row failed alone: an outage, or two poison messages (healthy stays as it is)
				fail(g.ms, err)
				nakRest()
				return
			}
		}
	}
	for ctx.Err() == nil {
		if cons == nil {
			if cons, err = newConsumer(); err != nil {
				log.Warn("re-creating consumer failed", "err", err)
				sleep(ctx, time.Second)
				continue
			}
		}
		fctx, cancel := context.WithTimeout(ctx, maxWait)
		batch, err := cons.Fetch(batchSize, jetstream.FetchMaxBytes(fetchMaxBytes), jetstream.FetchContext(fctx))
		var (
			delivered int
			msgs      []jetstream.Msg
			evs       []event.Raw
			suspects  []jetstream.Msg
			suspectEv []event.Raw
		)
		if err == nil {
			for m := range batch.Messages() {
				delivered++
				var r event.Raw
				if err := json.Unmarshal(m.Data(), &r); err != nil {
					log.Error("dropping undecodable message", "subject", m.Subject(), "err", err)
					_ = m.Term()
					continue
				}
				md, err := m.Metadata()
				// Delivered before, or replayed from the dead letters: an earlier attempt may have written it.
				r.Redelivered = err == nil && md.NumDelivered > 1 || m.Headers().Get(replayHeader) != ""
				if err == nil && md.NumDelivered > maxDeliver {
					suspects, suspectEv = append(suspects, m), append(suspectEv, r)
					continue
				}
				msgs, evs = append(msgs, m), append(evs, r)
			}
			err = batch.Error()
		}
		cancel()
		if err != nil && ctx.Err() == nil && !errors.Is(err, context.DeadlineExceeded) {
			log.Warn("fetch failed", "consumer", durable, "err", err)
			// Consumer gone or JetStream unavailable: status replies end a fetch at once, so without
			// a pause this would spin; re-create the consumer in case it was deleted.
			if errors.Is(err, jetstream.ErrConsumerDeleted) || errors.Is(err, jetstream.ErrConsumerNotFound) || errors.Is(err, nats.ErrNoResponders) {
				cons = nil
			}
			if delivered == 0 {
				sleep(ctx, time.Second)
			}
		}
		if len(suspects) > 0 {
			settle(prev) // the previous commit's result tells an outage from a poison message
			prev = nil
			isolate(suspects, suspectEv)
		}
		if len(evs) == 0 {
			if prev != nil && len(prev.done) > 0 { // idle: ack a finished commit without waiting for traffic
				settle(prev)
				prev = nil
			}
			continue
		}
		// Finish well inside the ack wait so a slow but successful batch is not redelivered meanwhile:
		// one deadline per batch from its fetch, covering the wait for the previous commit and its own.
		hctx, hcancel := context.WithTimeout(work, handlerTimeout)
		var commit func(context.Context) error
		err = safe.Call(func() (err error) { commit, err = h(hctx, evs); return err })
		settle(prev) // one commit at a time, in order
		prev = nil
		if err != nil {
			hcancel()
			healthy = false
			fail(msgs, err)
			continue
		}
		prev = &inflight{msgs: msgs, done: make(chan error, 1)}
		go func(done chan<- error) {
			defer hcancel()
			done <- safe.Call(func() error { return commit(hctx) })
		}(prev.done)
	}
	// Finish the in-flight commit on shutdown so it is not needlessly redelivered, but only within the shutdown
	// budget: a commit still running after finalSettle stays unacked, and its redelivery is deduplicated.
	if prev != nil {
		select {
		case err := <-prev.done:
			finish(prev, err)
		case <-time.After(grace):
			log.Warn("last batch still committing at shutdown; it will be redelivered", "consumer", durable, "events", len(prev.msgs))
		}
	}
	return nil
}

// run handles evs as one batch and commits it right away, within handlerTimeout. A panic is returned as an error.
func run(ctx context.Context, h Handler, evs []event.Raw) error {
	hctx, cancel := context.WithTimeout(ctx, handlerTimeout)
	defer cancel()
	return safe.Call(func() error {
		commit, err := h(hctx, evs)
		if err != nil {
			return err
		}
		return commit(hctx)
	})
}

// retryDelay doubles per delivery attempt: 1s, 2s, 4s … capped at 1m.
func retryDelay(m jetstream.Msg) time.Duration {
	n := uint64(1)
	if md, err := m.Metadata(); err == nil && md.NumDelivered > 0 {
		n = md.NumDelivered
	}
	return backoff(n)
}

func backoff(attempt uint64) time.Duration {
	if attempt > 7 {
		return time.Minute
	}
	return min(time.Second<<(attempt-1), time.Minute)
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Dead letters: a poison message (see Consume) moves to its own stream instead of being dropped, with the error in
// a header. ReplayDeadLetters puts them back into the event stream; every worker start does so once, so a deploy that
// fixes the cause (or an intermittent error that has passed) writes them after all, and a message that still fails
// returns here. After maxReplays replays a message stays in the stream: it is no longer replayed and expires after
// deadLetterMaxAge (or `adnek dead-letters --purge` removes it). The stream holds a tenth of the event stream's limit
// (deadLetterBytes).
const (
	DeadLetterStream = "ADNEK_DEAD_LETTERS"
	deadLetterPrefix = "adnek.dead"
	deadLetterMaxAge = 30 * 24 * time.Hour
	errorHeader      = "adnek-Error"
	replayHeader     = "adnek-Replay" // replays so far, set on replayed messages: ingest checks whether they were written already
	maxReplays       = 3
)

// aloneTries is how often a suspect may fail alone while other commits succeed before it is dead-lettered.
var aloneTries uint64 = 3

var deadLettersReplayed = promauto.NewCounter(prometheus.CounterOpts{
	Name: "adnek_queue_dead_letters_replayed_total",
	Help: "Dead-lettered messages put back into the event stream (ReplayDeadLetters, at worker start).",
})

// ensureDeadLetters creates or updates the dead-letter stream.
func ensureDeadLetters(ctx context.Context, js jetstream.JetStream, replicas int, maxBytes int64, log *slog.Logger) error {
	limit, err := keepLimit(ctx, js, DeadLetterStream, maxBytes, log)
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", DeadLetterStream, err)
	}
	_, err = js.CreateOrUpdateStream(ctx, jetstream.StreamConfig{
		Name: DeadLetterStream, Subjects: []string{deadLetterPrefix + ".>"}, Retention: jetstream.LimitsPolicy,
		Storage: jetstream.FileStorage, Replicas: replicas, MaxAge: deadLetterMaxAge, MaxBytes: limit,
		Discard: jetstream.DiscardOld,
	})
	if err != nil {
		return fmt.Errorf("ensure stream %s: %w", DeadLetterStream, err)
	}
	return nil
}

// streamSeq is m's sequence in the event stream (0 when unknown).
func streamSeq(m jetstream.Msg) uint64 {
	if md, err := m.Metadata(); err == nil {
		return md.Sequence.Stream
	}
	return 0
}

// deadLetter stores a copy of m with its last error in the dead-letter stream.
func deadLetter(ctx context.Context, js jetstream.JetStream, m jetstream.Msg, cause error) error {
	msg := nats.NewMsg(deadLetterPrefix + strings.TrimPrefix(m.Subject(), SubjectPrefix))
	msg.Data = m.Data()
	msg.Header.Set(errorHeader, clip.Bytes(cause.Error(), 500))
	if n := m.Headers().Get(replayHeader); n != "" {
		msg.Header.Set(replayHeader, n) // counts towards maxReplays
	}
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_, err := js.PublishMsg(pctx, msg)
	return err
}

// ReplayDeadLetters moves every dead letter replayed fewer than maxReplays times back into the event stream and
// returns how many it moved. Workers starting at once may replay the same message: its message id (the dead
// letter's sequence) lets the event stream drop the second copy, and a dead letter another worker already deleted
// is skipped.
func ReplayDeadLetters(ctx context.Context, js jetstream.JetStream) (int, error) {
	n := 0
	err := eachDeadLetter(ctx, js, func(s jetstream.Stream, raw *jetstream.RawStreamMsg) error {
		replays, _ := strconv.Atoi(raw.Header.Get(replayHeader))
		if replays >= maxReplays {
			return nil
		}
		msg := nats.NewMsg(SubjectPrefix + strings.TrimPrefix(raw.Subject, deadLetterPrefix))
		msg.Data = raw.Data
		msg.Header.Set(replayHeader, strconv.Itoa(replays+1))
		msg.Header.Set(nats.MsgIdHdr, "adnek-dead-"+strconv.FormatUint(raw.Sequence, 10))
		if _, err := js.PublishMsg(ctx, msg); err != nil {
			return fmt.Errorf("replay %d: %w", raw.Sequence, err)
		}
		if err := s.DeleteMsg(ctx, raw.Sequence); err != nil {
			if errors.Is(err, jetstream.ErrMsgDeleteUnsuccessful) {
				return nil // another worker replayed it first
			}
			return fmt.Errorf("delete %d: %w", raw.Sequence, err)
		}
		n++
		deadLettersReplayed.Inc()
		return nil
	})
	return n, err
}

// DeadLetter describes a dead-lettered message for `adnek dead-letters --show`.
type DeadLetter struct {
	Seq     uint64
	Time    time.Time
	Subject string
	Error   string
	Replays int // replays so far; at maxReplays it is no longer replayed
}

// ListDeadLetters returns every dead letter, oldest first.
func ListDeadLetters(ctx context.Context, js jetstream.JetStream) ([]DeadLetter, error) {
	var out []DeadLetter
	err := eachDeadLetter(ctx, js, func(_ jetstream.Stream, raw *jetstream.RawStreamMsg) error {
		replays, _ := strconv.Atoi(raw.Header.Get(replayHeader))
		out = append(out, DeadLetter{Seq: raw.Sequence, Time: raw.Time, Subject: raw.Subject,
			Error: raw.Header.Get(errorHeader), Replays: replays})
		return nil
	})
	return out, err
}

// PurgeDeadLetters deletes every dead letter and returns how many it deleted.
func PurgeDeadLetters(ctx context.Context, js jetstream.JetStream) (uint64, error) {
	n, err := DeadLetters(ctx, js)
	if err != nil || n == 0 {
		return 0, err
	}
	s, err := js.Stream(ctx, DeadLetterStream)
	if err == nil {
		err = s.Purge(ctx)
	}
	if err != nil {
		return 0, fmt.Errorf("dead letters: %w", err)
	}
	return n, nil
}

// eachDeadLetter calls fn for every message in the dead-letter stream (none when it does not exist).
func eachDeadLetter(ctx context.Context, js jetstream.JetStream, fn func(jetstream.Stream, *jetstream.RawStreamMsg) error) error {
	s, err := js.Stream(ctx, DeadLetterStream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("dead letters: %w", err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		return fmt.Errorf("dead letters: %w", err)
	}
	for seq := info.State.FirstSeq; info.State.Msgs > 0 && seq <= info.State.LastSeq; seq++ {
		raw, err := s.GetMsg(ctx, seq)
		if errors.Is(err, jetstream.ErrMsgNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("dead letters: read %d: %w", seq, err)
		}
		if err := fn(s, raw); err != nil {
			return fmt.Errorf("dead letters: %w", err)
		}
	}
	return nil
}

// DeadLetters returns how many dead letters the stream holds.
func DeadLetters(ctx context.Context, js jetstream.JetStream) (uint64, error) {
	s, err := js.Stream(ctx, DeadLetterStream)
	if errors.Is(err, jetstream.ErrStreamNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("dead letters: %w", err)
	}
	info, err := s.Info(ctx)
	if err != nil {
		return 0, fmt.Errorf("dead letters: %w", err)
	}
	return info.State.Msgs, nil
}
