package mcpserver

import (
	"context"
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/adnek-com/adnek/internal/authz"
	"github.com/adnek-com/adnek/internal/querylimit"
	"github.com/adnek-com/adnek/internal/semantic"
)

// get_forms and get_media: the forms and media reports (semantic.Engine.Forms, Media), aggregates only.

// FormsInput is the argument of get_forms.
type FormsInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website (site_id from list_sites)."`
	semantic.FormsQuery
}

// MediaInput is the argument of get_media.
type MediaInput struct {
	SiteID uint32 `json:"site_id" jsonschema:"The website (site_id from list_sites)."`
	semantic.MediaQuery
}

const formsDescription = `Form analytics of a website in from..to (needs the forms feature in the snippet; list_sites shows features). Per form (form: its data-adnek-form, id or name attribute, else form<N>; page: where it was viewed most): views (page loads where it came into view), starters (a field focused or changed), start_rate and conversion_rate (submissions / starters) in percent, submissions, abandons (started, then the page was left or the form removed), avg_seconds_to_submit.

Pass form to get only that form plus fields, its per-field funnel in form order: reached (started forms that touched the field), drop_offs (abandoned forms whose last touched field it was; the field where people give up), drop_off_rate, avg_seconds focused, avg_hesitation_seconds (first focus to first input), refocuses, corrections (deletions), invalid (browser validation failures). Field values are never collected.` + untrustedNote

const mediaDescription = `Media analytics of a website in from..to (needs the media feature in the snippet): HTML5 video and audio, YouTube and Vimeo embeds. Per media (media: URL without query, youtube.com/watch?v=<id> or vimeo.com/<id>; title; kind video, audio, youtube or vimeo; length_seconds): impressions (page loads where it was half in view or played), plays, play_rate and completion_rate in percent, reached_25/50/75 and completions (plays reaching that share of the length; the drop-off curve), watch_seconds (total) and avg_watch_seconds per play, pauses, seeks. Pass media to get only that one.` + untrustedNote

func (t tools) addFormsMedia(srv *mcp.Server, ann *mcp.ToolAnnotations) {
	if t.o.Forms != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "get_forms", Title: "Form analytics", Annotations: ann, Description: formsDescription}, t.getForms)
	}
	if t.o.Media != nil {
		mcp.AddTool(srv, &mcp.Tool{Name: "get_media", Title: "Media analytics", Annotations: ann, Description: mediaDescription}, t.getMedia)
	}
}

func (t tools) getForms(ctx context.Context, req *mcp.CallToolRequest, in FormsInput) (*mcp.CallToolResult, semantic.FormsReport, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, semantic.FormsReport{}, err
	}
	q := in.FormsQuery
	if q.Timezone == "" {
		q.Timezone = list[0].Timezone
	}
	rep, err := t.o.Forms(ctx, list[0].OrgID, in.SiteID, q)
	if err != nil {
		return nil, semantic.FormsReport{}, reportErr(ctx, "forms", err)
	}
	out := *rep
	out.Forms = make([]semantic.FormRow, len(rep.Forms))
	for i, r := range rep.Forms {
		r.Form, r.Page = clean(r.Form), clean(r.Page)
		out.Forms[i] = r
	}
	if rep.Fields != nil {
		out.Fields = make([]semantic.FormField, len(rep.Fields))
		for i, f := range rep.Fields {
			f.Field = clean(f.Field)
			out.Fields[i] = f
		}
	}
	tr, err := untrustedResult(out, []string{"form", "page", "field"})
	return tr, out, err
}

func (t tools) getMedia(ctx context.Context, req *mcp.CallToolRequest, in MediaInput) (*mcp.CallToolResult, semantic.MediaReport, error) {
	_, list, err := t.sites(ctx, req, authz.StatsRead, in.SiteID)
	if err != nil {
		return nil, semantic.MediaReport{}, err
	}
	q := in.MediaQuery
	if q.Timezone == "" {
		q.Timezone = list[0].Timezone
	}
	rep, err := t.o.Media(ctx, list[0].OrgID, in.SiteID, q)
	if err != nil {
		return nil, semantic.MediaReport{}, reportErr(ctx, "media", err)
	}
	out := semantic.MediaReport{Media: make([]semantic.MediaRow, len(rep.Media))}
	for i, r := range rep.Media {
		r.Media, r.Title, r.Kind = clean(r.Media), clean(r.Title), clean(r.Kind)
		out.Media[i] = r
	}
	tr, err := untrustedResult(out, []string{"media", "title", "kind"})
	return tr, out, err
}

// reportErr is the tool error of a failed report.
func reportErr(ctx context.Context, report string, err error) error {
	switch {
	case errors.Is(err, semantic.ErrInvalidQuery), errors.Is(err, querylimit.ErrBusy):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("query timed out; narrow the date range")
	}
	slog.ErrorContext(ctx, report, "err", err)
	return errors.New(report + " failed")
}
