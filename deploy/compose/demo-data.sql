-- Synthetic demo data for local development and design work (org 1, site 1, last 30 days).
-- Usage: docker exec -i adnek-dev-clickhouse-1 clickhouse-client --user adnek --password adnek -d adnek --multiquery < deploy/compose/demo-data.sql
-- Sessions have 1-4 actions (~30% bounces); attribution (channel, referrer_host, utm_source, utm_medium, entry_path), geo and
-- device are visit-level like the ingest worker writes them: identical on all actions, entry_path = page of the session's first
-- action; channel matches what enrich.Channel derives from referrer and UTMs.
-- ponytail: raw INSERT bypasses the pipeline, so a visitor's sessions (vis = h % 40000, random starts) may overlap or sit within
-- 30 minutes of each other, which the session store would merge (~100 pairs); replace with a `adnek demo` generator that posts
-- through the collector if we need realistic sessionisation.
INSERT INTO events (org_id, site_id, ts, event_id, session_id, visitor_id, type, name, url, path, host, title,
                    referrer_host, channel, utm_source, utm_medium, entry_path, country, region, device_type, os, browser, screen, language)
SELECT
    1, 1, ts, generateUUIDv4(n), sid + 1, vis + 1,
    if(cityHash64(n, 'type') % 10 = 0, 'event', 'pageview') AS type,
    if(type = 'event', ['signup', 'newsletter', 'download_whitepaper', 'start_trial'][1 + cityHash64(n, 'name') % 4], '') AS name,
    concat('https://demo.adnek.dev', page.1), page.1, 'demo.adnek.dev', page.2,
    ch.2, ch.1, ch.3, ch.4, entry,
    ['DE', 'DE', 'DE', 'AT', 'CH', 'US', 'US', 'GB', 'FR', 'NL', 'PL', 'ES'][1 + h % 12] AS country,
    -- region as enrich writes it: ISO 3166-2 where the map has geometry (DE/AT/CH/US), else the DB-IP name; ~2% unknown
    if(rg % 50 = 0, '', multiIf(
        country = 'DE', ['DE-BY', 'DE-BY', 'DE-NW', 'DE-NW', 'DE-NW', 'DE-BE', 'DE-BE', 'DE-BW', 'DE-HE', 'DE-HH', 'DE-NI', 'DE-SN', 'DE-RP', 'DE-SH', 'DE-TH'][1 + rg % 15],
        country = 'AT', ['AT-9', 'AT-9', 'AT-9', 'AT-6', 'AT-4', 'AT-3', 'AT-5', 'AT-7', 'AT-2', 'AT-8'][1 + rg % 10],
        country = 'CH', ['CH-ZH', 'CH-ZH', 'CH-ZH', 'CH-GE', 'CH-BE', 'CH-BS', 'CH-VD', 'CH-LU', 'CH-SG', 'CH-TI', 'CH-AG', 'CH-ZG'][1 + rg % 12],
        country = 'US', ['US-CA', 'US-CA', 'US-CA', 'US-NY', 'US-NY', 'US-TX', 'US-WA', 'US-MA', 'US-IL', 'US-FL', 'US-CO', 'US-GA'][1 + rg % 12],
        country = 'GB', ['England', 'England', 'England', 'Scotland', 'Wales'][1 + rg % 5],
        country = 'FR', ['Île-de-France', 'Île-de-France', 'Auvergne-Rhône-Alpes', 'Occitanie', 'Hauts-de-France'][1 + rg % 5],
        country = 'NL', ['North Holland', 'North Holland', 'South Holland', 'Utrecht', 'North Brabant'][1 + rg % 5],
        country = 'PL', ['Mazovia', 'Lesser Poland', 'Lower Silesia', 'Greater Poland'][1 + rg % 4],
        country = 'ES', ['Madrid', 'Madrid', 'Catalonia', 'Andalusia', 'Valencia'][1 + rg % 5],
        '')) AS region,
    dev.1, dev.2, dev.3,
    if(dev.1 = 'desktop', '1920x1080', '390x844'),
    ['de-DE', 'de-DE', 'en-US', 'en-GB', 'fr-FR'][1 + h % 5]
FROM
(
    SELECT
        number AS n,
        intDiv(number, 4) AS sid,
        number % 4 AS step,
        cityHash64(sid) AS h,
        cityHash64(sid + 1, 'region') AS rg, -- = cityHash64(session_id, 'region'), so a region-only reload can recompute it
        cityHash64(number, 'row') AS rh,
        [1, 1, 1, 2, 2, 3, 4, 4, 4, 4][1 + intDiv(h, 1009) % 10] AS actions,
        h % 40000 AS vis,
        now64(3) - toIntervalSecond(h % (30 * 86400)) AS start,
        start + toIntervalSecond(step * 47) AS ts,
        [('/', 'Home'), ('/', 'Home'), ('/pricing', 'Pricing'), ('/features', 'Features'),
         ('/blog/privacy-first-analytics', 'Privacy-first analytics'), ('/blog/self-hosted-analytics', 'Self-hosted analytics'),
         ('/docs/getting-started', 'Getting started'), ('/docs/api', 'API reference'), ('/signup', 'Sign up'),
         ('/about', 'About')] AS pages,
        pages[1 + rh % 10] AS page,
        -- the first action's row number is sid * 4, so this is the page of step 0
        pages[1 + cityHash64(sid * 4, 'row') % 10].1 AS entry,
        -- (channel, referrer_host, utm_source, utm_medium)
        [('direct', '', '', ''), ('direct', '', '', ''), ('search', 'google.com', '', ''), ('search', 'google.com', '', ''),
         ('search', 'google.com', '', ''), ('search', 'bing.com', '', ''), ('search', 'duckduckgo.com', '', ''),
         ('social', 'linkedin.com', '', ''), ('social', 'reddit.com', '', ''), ('ai_assistant', 'chatgpt.com', 'chatgpt.com', ''),
         ('ai_assistant', 'perplexity.ai', '', ''), ('campaign', '', 'newsletter', 'newsletter'),
         ('website', 'news.ycombinator.com', '', ''), ('email', '', 'mailchimp', 'email')][1 + h % 14] AS ch,
        [('desktop', 'Windows', 'Chrome'), ('desktop', 'Windows', 'Edge'), ('desktop', 'Mac', 'Safari'),
         ('desktop', 'Mac', 'Chrome'), ('desktop', 'Linux', 'Firefox'), ('mobile', 'iOS', 'Mobile Safari'),
         ('mobile', 'iOS', 'Mobile Safari'), ('mobile', 'Android', 'Chrome Mobile'), ('tablet', 'iOS', 'Mobile Safari')][1 + intDiv(h, 7) % 9] AS dev
    FROM numbers(240000)
)
-- weekday pattern + growth trend: fewer sessions on weekends and further in the past (per session, by its start)
WHERE (toDayOfWeek(start) < 6 OR h % 3 = 0)
  AND step < actions
  AND (h % 100) < 55 + 45 * (1 - dateDiff('second', start, now64(3)) / (30 * 86400));
