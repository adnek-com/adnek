# Form and media analytics

Two optional features of a website: **Form analytics** shows where visitors start, finish or give up a form and which
field holds them up; **Media analytics** shows how often videos and audio are played, how far, and for how long.
Both are off by default. Turn them on in Settings › Features (Form analytics, Media analytics), then copy the snippet
again from Settings › Tracking & snippets: it gains `data-forms="true"` and `data-media="true"`, which load the
tracker extension (`/adnek-ext.js`, about 3.8 KB gzipped with both) next to the script. Reports: Behavior › Forms
and Behavior › Media.

```html
<script defer src="https://analytics.example.com/adnek.js" data-site="1" data-forms="true" data-media="true"></script>
```

With the npm package `@adnek/tracker`, pass `forms: true` and `media: true` to `init()`.

Neither feature reads or stores anything on the device. Their events follow the website's consent mode like every
other event (held until consent with `data-require-consent`, never with a stored id in cookieless mode), they are
erased by the GDPR tools and the retention period with the rest of a visit, and they never count as an action: turning
the features on changes no visit count, bounce rate or visit duration of the existing reports.

## Forms

The extension watches every `<form>` on the page, also forms added later (single-page apps, dialogs). Per form and
page load it sends:

| Step | When |
|---|---|
| view | The form first scrolls into view. |
| start | A field of the form is focused or changed for the first time (or a submit is tried). |
| submit | The form is submitted (the browser's `submit` event: after its own validation, also for forms sent by script). |
| abandon | After a start, the page is left or the form removed from the page without a submit. |

Submit and abandon carry, per field the visitor touched, the time the field was focused, the time from its first focus
to the first input (**hesitation**), how often it was focused again (**refocuses**), how often text was deleted while
typing (**corrections**) and how often the browser reported it invalid on a submit attempt; abandon also names the
last field touched. **Values are never read**: a field is known only by its `name`, else its `id`, else its label.

Names: a form is named by its `data-adnek-form` attribute, else its `id` or `name`, else `form1`, `form2`, … by its
position on the page (give forms without an id a `data-adnek-form` so the name survives layout changes). In field
names, characters other than letters, digits, `.` and `-` become `_` (`user[email]` → `user_email_`).

```html
<form data-adnek-form="Newsletter">…</form>
<input type="password" name="pin" data-adnek-ignore>   <!-- not tracked -->
<form data-adnek-ignore>…</form>                        <!-- the whole form is not tracked -->
```

`data-adnek-ignore` on a form, a field or any element around them leaves them out.

**Report** (Behavior › Forms): per form the views, starters, start rate (starters ÷ views), submissions, conversion
rate (submissions ÷ starters) and average time from the start to the submit. A form opens its **field funnel**: the
fields in form order with how many started forms reached each one, the drop-offs (abandoned forms whose last touched
field it was: the field where people give up), the drop-off rate, the average time in the field, hesitation,
refocuses, corrections and invalid reports.

Limits: only fields inside a `<form>` element are tracked; per form at most 28 fields are reported (the first 28 in
form order); fields of type `hidden`, `submit`, `button`, `reset` and `image` are skipped.

## Media

The extension finds `<video>` and `<audio>` elements and YouTube (`youtube.com/embed/…`, `youtube-nocookie.com/embed/…`)
and Vimeo (`player.vimeo.com/video/…`) embeds, also ones added later. It talks to the YouTube and Vimeo players
through their `postMessage` interfaces and loads no script of theirs. A YouTube embed without `enablejsapi=1` in its
URL is reloaded once with it (the player sends no events otherwise); add the parameter to your embed code to avoid
the reload.

Per media and page load it sends an **impression** (half of it in view, or its first play), the first **play**
(resuming after a pause is no new play), **progress** at 25, 50, 75 and 100 % of the length, and the **time watched**
so far whenever the page is hidden or the media removed. Every event repeats the time watched (skipped parts do not
count), the length, pauses and seeks.

Names: HTML5 media are named by `data-adnek-media`, else their source URL without its query string (signed URLs and
tokens are not stored), else the page URL (streams from a `blob:` source); YouTube as
`https://www.youtube.com/watch?v=<id>` and Vimeo as `https://vimeo.com/<id>`. The title is the element's `title` or
`aria-label`, the YouTube video title, or the Vimeo embed's `title` attribute. `data-adnek-ignore` leaves a media out.

**Report** (Behavior › Media): per media the impressions, plays, play rate (plays ÷ impressions), completion rate
(plays that reached the end ÷ plays), average and total time watched. A media opens its **drop-off by progress**: the
plays that reached 25, 50, 75 % and the end.

Limits: a seek in a YouTube video is counted only while it plays (its interface reports no seek); live streams have no
length, so no progress.

## Wire format

Form and media events are passive: they join the open visit and never start one. One sent after the visit has ended
(a tab left open past the visit timeout) still counts in these reports, without a visit.

Both send passive events through the tracker (`adnek('form' | 'media', name, {value, props})`; server-side senders use
the same fields on [`POST /api/event`](server-side.md)):

| Type | `name` | `value` | `props` |
|---|---|---|---|
| `form` | The form | Seconds since the start (submit, abandon) | `action`: `view`, `start`, `submit` or `abandon`; `last`: the last field touched; `f.<field>`: `"ms,hesitation,focuses,corrections,invalid,position"` (hesitation empty without input) |
| `media` | The media URL | Seconds watched so far | `action`: `impression`, `play`, `progress` or `time`; `progress`: 25, 50, 75 or 100; `mid`: the media's id on the page load; `kind` (`video`, `audio`, `youtube`, `vimeo`), `title`, `length` (seconds), `pauses`, `seeks` |

Like engagement reports, these events stop after 29 minutes without any other event, so a late one cannot start a
visit of its own. The REST endpoints are `GET /api/v1/sites/{id}/forms` and `GET /api/v1/sites/{id}/media`, the MCP
tools `get_forms` and `get_media` ([API and MCP](../mcp.md#tools)).
