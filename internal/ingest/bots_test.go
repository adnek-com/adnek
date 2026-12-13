package ingest

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/session"
)

type fakeBots struct{ rows []event.BotRow }

func (f *fakeBots) WriteBotHits(_ context.Context, rows []event.BotRow) error {
	f.rows = append(f.rows, rows...)
	return nil
}

// TestHandleBots: bot hits go to bot_hits only (host without www, path), never to events or sessions.
func TestHandleBots(t *testing.T) {
	t0 := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	bot := raw(1, 0, t0, "https://www.shop.de/docs?x=1")
	bot.OrgID, bot.Type = 9, event.TypeBotHit
	bot.Bot = &event.BotHit{Name: "GPTBot", Category: "ai", Status: 200, Source: event.BotSourceLog}
	pv := raw(1, 7, t0, "https://shop.de/")
	pv.Type = event.TypePageview
	w, b := &fakeWriter{}, &fakeBots{}
	worker := NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, slog.New(slog.NewTextHandler(io.Discard, nil))).StoreBots(b)
	if err := handle(worker, []event.Raw{bot, pv}); err != nil {
		t.Fatal(err)
	}
	if len(w.events) != 1 || w.events[0].Type != event.TypePageview {
		t.Errorf("events = %+v", w.events)
	}
	want := event.BotRow{OrgID: 9, SiteID: 1, Timestamp: t0, HitID: bot.EventID, Bot: "GPTBot", Category: "ai", Host: "shop.de",
		Path: "/docs", Status: 200, Source: event.BotSourceLog}
	if len(b.rows) != 1 || b.rows[0] != want {
		t.Errorf("bot rows = %+v", b.rows)
	}
	// Without a bot writer they are dropped, still not written as events.
	w = &fakeWriter{}
	if err := handle(NewWorker(w, session.NewMemory(30*time.Minute, 0), fakeEnricher{}, slog.New(slog.NewTextHandler(io.Discard, nil))), []event.Raw{bot}); err != nil || len(w.events) != 0 {
		t.Errorf("no writer: %v, %d events", err, len(w.events))
	}
}
