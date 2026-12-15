package semantic

// Media analytics over the media events (event.TypeMedia, docs/tracking/forms-and-media.md): per media and page load
// (props mid) the tracker sends an impression, the first play, progress at 25/50/75/100 % and the time watched so far
// when the page is hidden; every event repeats the seconds watched in value, so a page load counts its largest.
// Aggregates only.

import (
	"context"
	"fmt"

	"github.com/adnek-com/adnek/internal/event"
)

// MediaQuery selects the period of the media report and, optionally, one media.
type MediaQuery struct {
	From     string `query:"from" json:"from" doc:"First day, YYYY-MM-DD, inclusive (required)." jsonschema:"First day, YYYY-MM-DD, inclusive."`
	To       string `query:"to" json:"to" doc:"Last day, YYYY-MM-DD, inclusive (required)." jsonschema:"Last day, YYYY-MM-DD, inclusive."`
	Timezone string `query:"timezone" json:"timezone,omitempty" doc:"IANA timezone for the day boundaries; default: the site's." jsonschema:"IANA timezone of the day boundaries, default the site's."`
	Media    string `query:"media" json:"media,omitempty" maxLength:"200" doc:"One media (its media URL in the list): only it." jsonschema:"One media (media from an earlier call): only it."`
}

// MediaRow are the figures of one video or audio.
type MediaRow struct {
	Media          string   `json:"media" doc:"The media: its URL without query (HTML5), youtube.com/watch?v=<id> or vimeo.com/<id>; the page URL for streams without one."`
	Title          string   `json:"title" doc:"Its title, if the page or player names it."`
	Kind           string   `json:"kind" doc:"video or audio (HTML5), youtube or vimeo."`
	LengthSeconds  float64  `json:"length_seconds" doc:"Its length in seconds; 0 when unknown (live streams)."`
	Impressions    uint64   `json:"impressions" doc:"Page loads on which it was at least half in view or played."`
	Plays          uint64   `json:"plays" doc:"Page loads on which it was played (resumes after a pause are no new play)."`
	PlayRate       *float64 `json:"play_rate" doc:"plays / impressions in percent (1 decimal); null without impressions."`
	Reached25      uint64   `json:"reached_25" doc:"Plays that reached 25 % of the length."`
	Reached50      uint64   `json:"reached_50" doc:"Plays that reached 50 %."`
	Reached75      uint64   `json:"reached_75" doc:"Plays that reached 75 %."`
	Completions    uint64   `json:"completions" doc:"Plays that reached the end."`
	CompletionRate *float64 `json:"completion_rate" doc:"completions / plays in percent (1 decimal); null without plays."`
	WatchSeconds   float64  `json:"watch_seconds" doc:"Total time watched (or listened), seconds; seeking skips are not counted."`
	AvgWatch       *float64 `json:"avg_watch_seconds" doc:"watch_seconds / plays (1 decimal); null without plays."`
	Pauses         uint64   `json:"pauses" doc:"Pauses during plays, summed."`
	Seeks          uint64   `json:"seeks" doc:"Seeks during plays, summed (YouTube: only while playing)."`
}

// MediaReport is the media report of one site.
type MediaReport struct {
	Media []MediaRow `json:"media" nullable:"false" doc:"Per media, by impressions (at most 500); with media, only that one."`
}

// MediaFunc computes the report (Engine.Media); querylimit wraps it.
type MediaFunc func(ctx context.Context, orgID, siteID uint32, q MediaQuery) (*MediaReport, error)

// Media computes the media report of site siteID of org orgID over the query's days. The caller authorizes the site
// (stats:read).
//
// Shape: the inner query folds each page load of a media (session, mid) into what it reached; the outer one counts
// page loads per media.
func (e *Engine) Media(ctx context.Context, orgID, siteID uint32, q MediaQuery) (*MediaReport, error) {
	ctx = scoped(ctx, orgID, nil, nil) // row policies (tenant.go)
	start, end, _, _, err := parsePeriod(q.From, q.To, q.Timezone, maxRangeDays)
	if err != nil {
		return nil, err
	}
	where := "org_id = ? AND site_id = ? AND type = '" + event.TypeMedia + "' AND ts >= ? AND ts < ?"
	args := []any{orgID, siteID, start, end}
	if q.Media != "" {
		where += " AND name = ?"
		args = append(args, q.Media)
	}
	act := "props['" + event.PropAction + "']"
	reached := func(p string) string { return "countIf(played AND prog >= " + p + ")" }
	sql := "SELECT name, anyIf(title, title != ''), any(kind), max(len), countIf(imp OR played), countIf(played), " +
		reached("25") + ", " + reached("50") + ", " + reached("75") + ", " + reached("100") + ", sum(watched), " +
		"sumIf(pauses, played), sumIf(seeks, played) FROM (SELECT name, max(" + act + " = 'impression') AS imp, " +
		"max(" + act + " = 'play') AS played, max(toUInt8OrZero(props['" + event.PropProgress + "'])) AS prog, max(value) AS watched, " +
		"max(toFloat64OrZero(props['" + event.PropLength + "'])) AS len, any(props['kind']) AS kind, anyLast(props['title']) AS title, " +
		"max(toUInt64OrZero(props['pauses'])) AS pauses, max(toUInt64OrZero(props['seeks'])) AS seeks " +
		"FROM events WHERE " + where + " GROUP BY name, session_id, props['" + event.PropMediaID + "']) " +
		"GROUP BY name ORDER BY 5 DESC, 6 DESC, name LIMIT 500"
	ctx, cancel := e.queryContext(ctx)
	defer cancel()
	rows, err := e.conn.Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("media: %w", err)
	}
	defer rows.Close()
	out := &MediaReport{Media: []MediaRow{}}
	for rows.Next() {
		var r MediaRow
		if err := rows.Scan(&r.Media, &r.Title, &r.Kind, &r.LengthSeconds, &r.Impressions, &r.Plays, &r.Reached25, &r.Reached50,
			&r.Reached75, &r.Completions, &r.WatchSeconds, &r.Pauses, &r.Seeks); err != nil {
			return nil, fmt.Errorf("media: scan: %w", err)
		}
		r.PlayRate = pct(float64(r.Plays), float64(r.Impressions))
		r.CompletionRate = pct(float64(r.Completions), float64(r.Plays))
		if r.Plays > 0 {
			r.AvgWatch = ptr(round1(r.WatchSeconds / float64(r.Plays)))
		}
		r.LengthSeconds, r.WatchSeconds = round1(r.LengthSeconds), round1(r.WatchSeconds)
		out.Media = append(out.Media, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("media: %w", err)
	}
	return out, nil
}
