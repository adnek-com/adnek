//go:build integration

package semantic_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/testcontainers/testcontainers-go"
	tcclickhouse "github.com/testcontainers/testcontainers-go/modules/clickhouse"

	"github.com/adnek-com/adnek/internal/event"
	"github.com/adnek-com/adnek/internal/semantic"
	"github.com/adnek-com/adnek/internal/storage/clickhouse"
)

// TestIntegrationBots checks the Bots and AI traffic reports against bot_hits and events: a hit written twice counts
// once (FINAL), categories, sources, top bots and pages, the trend in the site's zone, and the four AI kinds.
func TestIntegrationBots(t *testing.T) {
	ctx := t.Context()
	ctr, err := tcclickhouse.Run(ctx, "clickhouse/clickhouse-server:25.8-alpine",
		tcclickhouse.WithDatabase("adnek"), tcclickhouse.WithUsername("adnek"), tcclickhouse.WithPassword("adnek"))
	testcontainers.CleanupContainer(t, ctr)
	if err != nil {
		t.Fatal(err)
	}
	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := clickhouse.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	db, err := clickhouse.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	day := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	hit := func(site uint32, at time.Time, bot, cat, path, src string, status uint16) event.BotRow {
		return event.BotRow{OrgID: 1, SiteID: site, Timestamp: at, HitID: uuid.New(), Bot: bot, Category: cat, Host: "shop.de",
			Path: path, Status: status, Source: src}
	}
	dup := hit(1, day, "GPTBot", "ai", "/docs", event.BotSourceLog, 200)
	rows := []event.BotRow{
		dup,
		hit(1, day.Add(time.Hour), "GPTBot", "ai", "/pricing", event.BotSourceLog, 404),
		hit(1, day.Add(24*time.Hour), "Googlebot", "search", "/docs", event.BotSourceLog, 200),
		hit(1, day, "ChatGPT-User", "ai_user", "/docs", event.BotSourceCloudflare, 200),
		hit(1, day, "HeadlessChrome", "automation", "/", event.BotSourceTracker, 0),
		hit(1, day.AddDate(0, 0, -20), "GPTBot", "ai", "/old", event.BotSourceLog, 200), // before the range
		hit(2, day, "GPTBot", "ai", "/other-site", event.BotSourceLog, 200),
	}
	if err := db.WriteBotHits(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := db.WriteBotHits(ctx, []event.BotRow{dup}); err != nil { // a re-import
		t.Fatal(err)
	}
	ev := func(session uint64, at time.Time, channel, ref, agent, path string) event.Event {
		return event.Event{OrgID: 1, SiteID: 1, Timestamp: at, EventID: uuid.New(), SessionID: session, VisitorID: session,
			Type: event.TypePageview, Path: path, EntryPath: path, Channel: channel, ReferrerHost: ref, AIAgent: agent}
	}
	evs := []event.Event{
		ev(1, day, "ai_assistant", "chatgpt.com", "", "/docs"),
		ev(1, day.Add(time.Minute), "ai_assistant", "chatgpt.com", "", "/docs"),
		ev(2, day, "ai_assistant", "perplexity.ai", "", "/pricing"),
		ev(3, day, "direct", "", "chatgpt.com", "/signup"),
		ev(4, day, "search", "google.com", "", "/"),
	}
	if err := db.WriteEvents(ctx, evs); err != nil {
		t.Fatal(err)
	}

	eng := semantic.NewEngine(db.Conn, semantic.DefaultCatalog(), 30*time.Second)
	rep, err := eng.Bots(ctx, 1, 1, semantic.BotsQuery{From: "2026-03-01", To: "2026-03-31", Timezone: "Europe/Berlin"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Hits != 5 || rep.Bots != 4 || rep.Pages != 3 {
		t.Errorf("totals = %d hits, %d bots, %d pages", rep.Hits, rep.Bots, rep.Pages)
	}
	if len(rep.Categories) != 4 || rep.Categories[0] != (semantic.BotCount{Name: "ai", Hits: 2}) {
		t.Errorf("categories = %+v", rep.Categories)
	}
	if len(rep.Sources) != 3 || rep.Sources[0] != (semantic.BotCount{Name: "log", Hits: 3}) {
		t.Errorf("sources = %+v", rep.Sources)
	}
	if b := rep.TopBots[0]; b.Bot != "GPTBot" || b.Hits != 2 || b.Pages != 2 || b.Errors != 1 || b.LastSeen != "2026-03-10T13:00:00Z" {
		t.Errorf("top bot = %+v", b)
	}
	if p := rep.TopPages[0]; p.Path != "/docs" || p.Hits != 3 || p.Bots != 3 {
		t.Errorf("top page = %+v", p)
	}
	if len(rep.Trend) != 4 || rep.Trend[len(rep.Trend)-1] != (semantic.BotTrendPoint{Day: "2026-03-11", Category: "search", Hits: 1}) {
		t.Errorf("trend = %+v", rep.Trend)
	}
	only, err := eng.Bots(ctx, 1, 1, semantic.BotsQuery{From: "2026-03-01", To: "2026-03-31", Bot: "GPTBot"})
	if err != nil || only.Hits != 2 || len(only.TopPages) != 2 {
		t.Errorf("bot filter: %+v, %v", only, err)
	}
	if _, err := eng.Bots(ctx, 1, 1, semantic.BotsQuery{From: "2026-03-01", To: "2026-03-31", Category: "nope"}); err == nil {
		t.Error("unknown category accepted")
	}

	ai, err := eng.AITraffic(ctx, 1, 1, semantic.AITrafficQuery{From: "2026-03-01", To: "2026-03-31", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if ai.Referrals.Total != 2 || len(ai.Referrals.Sources) != 2 || ai.Referrals.Pages[0].Count != 1 {
		t.Errorf("referrals = %+v", ai.Referrals)
	}
	if ai.Agents.Total != 1 || ai.Agents.Sources[0] != (semantic.AISource{Name: "chatgpt.com", Count: 1}) || ai.Agents.Pages[0].Path != "/signup" {
		t.Errorf("agents = %+v", ai.Agents)
	}
	if ai.Fetches.Total != 1 || ai.Fetches.Sources[0].Name != "ChatGPT-User" {
		t.Errorf("fetches = %+v", ai.Fetches)
	}
	if ai.Crawlers.Total != 2 || ai.Crawlers.Sources[0] != (semantic.AISource{Name: "GPTBot", Count: 2}) || len(ai.Crawlers.Pages) != 2 {
		t.Errorf("crawlers = %+v", ai.Crawlers)
	}
	if want := []semantic.AITrendPoint{{Day: "2026-03-10", Kind: semantic.AIReferrals, Count: 2}, {Day: "2026-03-10", Kind: semantic.AIAgents, Count: 1},
		{Day: "2026-03-10", Kind: semantic.AIFetches, Count: 1}, {Day: "2026-03-10", Kind: semantic.AICrawlers, Count: 2}}; !slices.Equal(ai.Trend, want) {
		t.Errorf("trend = %+v", ai.Trend)
	}
	// DATA-9: one grouping-sets pass per kind keeps the top sources and pages but every day, and counts the total.
	const aiMany = 12 // bots, paths and days: more than the 10 top rows
	var many []event.BotRow
	for i := range aiMany {
		many = append(many, hit(3, day.AddDate(0, 0, i-aiMany+1), fmt.Sprintf("Bot%02d", i), "ai", fmt.Sprintf("/p%02d", i), event.BotSourceLog, 200))
	}
	if err := db.WriteBotHits(ctx, append(many, hit(3, day, "Bot00", "ai", "/p00", event.BotSourceLog, 200))); err != nil {
		t.Fatal(err)
	}
	ai, err = eng.AITraffic(ctx, 1, 3, semantic.AITrafficQuery{From: "2026-02-01", To: "2026-03-31", Timezone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if c := ai.Crawlers; c.Total != aiMany+1 || len(c.Sources) != 10 || c.Sources[0] != (semantic.AISource{Name: "Bot00", Count: 2}) ||
		c.Sources[1].Name != "Bot01" || len(c.Pages) != 10 || c.Pages[0].Path != "/p00" {
		t.Errorf("crawlers of many bots = %+v", c)
	}
	if len(ai.Trend) != aiMany || ai.Trend[0].Day != "2026-02-27" || ai.Trend[aiMany-1] != (semantic.AITrendPoint{Day: "2026-03-10", Kind: semantic.AICrawlers, Count: 2}) {
		t.Errorf("trend of many bots = %+v", ai.Trend)
	}
	if ai.Referrals.Total != 0 || len(ai.Referrals.Sources) != 0 {
		t.Errorf("referrals without any = %+v", ai.Referrals)
	}

	// Site deletion removes the bot hits too.
	if err := db.DeleteSiteEvents(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	if rep, err := eng.Bots(ctx, 1, 1, semantic.BotsQuery{From: "2026-03-01", To: "2026-03-31"}); err != nil || rep.Hits != 0 {
		t.Errorf("after deletion: %+v, %v", rep, err)
	}
}
