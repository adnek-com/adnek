# Bots and AI traffic

Two reports show the traffic that is not a person reading your website: **Bots** (crawlers, AI bots, link previews,
monitors and scripts) and **AI traffic** (everything AI assistants and AI crawlers do with your pages). Both are on
every website, in the **Bots & AI** group of the report list; there is nothing to switch on. They are also in the
[REST API and MCP](../api-and-mcp.md) (`get_bots`, `get_ai_traffic`).

## Where bot data comes from

adnek never counts bots as visits. What it can see of them depends on the source:

| Source | What it sees | Set up |
|---|---|---|
| Tracker (`tracker`) | Only bots that run JavaScript: headless browsers, some SEO tools and previews, a few AI agents. Googlebot renders pages but rarely sends analytics requests; GPTBot, ClaudeBot and ChatGPT-User do not run JavaScript at all | Nothing: dropped bot pageviews are kept as bot hits |
| Server logs (`log`) | Every request that reached your web server: all crawlers, AI fetchers and scripts | [Log import](server-logs.md) |
| CloudFront logs (`cloudfront`) | Every request CloudFront served, cached ones included | [Log import](server-logs.md#cloudfront) |
| Cloudflare (`cloudflare`) | Every request Cloudflare served, cached ones included | [Cloudflare](cloudflare.md) |

So with the tracker alone, the reports show a small part of the bot traffic. The **Sources** list of the Bots report
says which sources contributed; without a server-side source, read the crawler figures as "at least".

A bot hit stores the time, the bot's name (the product token of its user agent, such as `GPTBot`), its category, the
host and path (no query string), the response status when the source knows it, and the source. No IP address and no
user agent are stored ([data inventory](../privacy/data-inventory.md#2-what-is-stored-per-event)). Bot hits are kept
13 months (or less with the website's retention) and are deleted with the website.

**Why it is always on:** bot hits hold no personal data and do not change any figure about people. Tracker bot hits
are bounded by the collector's per-address rate limit; server-side sources only add data when you send logs.

## Bots

- **Figures:** bot requests, distinct bots, distinct pages they requested.
- **Trend:** requests per day, stacked by category.
- **Categories:** search engines (`search`), AI crawlers (`ai`), AI assistants fetching for a person (`ai_user`), link
  previews (`preview`), monitors (`monitor`), scripts and headless browsers (`automation`), other crawlers (`crawler`:
  SEO tools, ad verification, scanners, archives, feed readers), and requests without a user agent (`no_ua`). The
  classification is the one the collector uses to drop bots ([tracking](README.md#bot-filtering)).
- **Top bots:** requests, distinct pages, error responses (status 400 and higher; server-side sources only) and when
  the bot was last seen. Pick a bot to see the pages it requested.
- **Top pages:** requests, distinct bots and error responses per path. Pages that crawlers hit with 404s are links to
  fix.

## AI traffic

One view of four kinds of AI traffic, each with its total, its top sources and its top pages, and one trend:

| Kind | What it counts | Detected by | Unit |
|---|---|---|---|
| Referrals from AI assistants | People who followed a link in ChatGPT, Claude, Perplexity, Gemini, Copilot, … | The `ai_assistant` channel (referrer host or `utm_source`) | Visits |
| AI agents | Agents that browse your website for a person and identify themselves | The `Signature-Agent` request header of signed agents (Web Bot Auth), e.g. ChatGPT agent | Visits |
| AI fetches | Pages an AI assistant fetched because a person asked it something | User agents ChatGPT-User, Claude-User, Perplexity-User, MistralAI-User, Meta's fetcher, Google-Agent, Manus, Devin; Cloudflare's verified category "AI Assistant" | Requests |
| AI crawlers | Crawlers that collect pages for AI training and AI search | User agents GPTBot, ClaudeBot, PerplexityBot, CCBot, Bytespider, Google-Extended, … | Requests |

Visits and requests are different units; the report never adds them up.

**What cannot be detected.** Agentic browsers that use a normal browser engine and do not sign their requests
(ChatGPT Atlas, Perplexity Comet, browser automation with a spoofed user agent) look exactly like a person's browser:
they are counted as people. adnek does not verify the signature of `Signature-Agent`; a client that forges the header
only marks its own visit as an agent's. AI fetches and crawlers rarely run JavaScript, so without imported server logs
or Cloudflare logs they are close to zero, which means "not measured", not "none". AI assistants that open links in an
in-app browser without a referrer arrive as direct traffic.

Agent visits stay in all other reports as visits (an agent acting for a person is close to a person's visit); the
AI traffic report shows how many there were.
