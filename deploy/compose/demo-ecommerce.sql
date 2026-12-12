-- Synthetic ecommerce demo data: a coffee shop over the last 30 days. Adds rows, deletes nothing.
-- Create the site first (org 1, ecommerce reports on), then load it with that site id:
--   curl -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
--     -d '{"org_id":1,"name":"Demo shop","domain":"shop.adnek.example","timezone":"Europe/Berlin","currency":"EUR"}' http://localhost:8080/api/v1/sites
--   curl -X PATCH -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' -d '{"ecommerce_enabled":true}' http://localhost:8080/api/v1/sites/<id>
--   docker exec -i adnek-dev-clickhouse-1 clickhouse-client --user adnek --password adnek -d adnek --param_site=<id> --multiquery < deploy/compose/demo-ecommerce.sql
-- Visits: an entry page, 0-3 product pages (pageview + product_view), ~7 % a cart (cart page + cart_update), ~40 % of carts an
-- order (checkout, order, thank-you page). Orders: 1-3 distinct products, prices incl. 19 % VAT, shipping 4.90 below 50 EUR,
-- 10 % discount on every sixth order. Attribution, geo and device are visit-level like the ingest worker writes them.
-- Amounts are computed in Float64 and stored through toString(round(x, 2)): a direct toDecimal64 truncates 52.79999… to 52.7999.
-- ponytail: raw INSERTs bypass the collector and the worker (no order dedup, no sessionisation); fine for design work.

CREATE TEMPORARY TABLE shop_products AS
SELECT * FROM values('i UInt8, sku String, name String, category String, price Decimal(18, 4)',
    (1, 'MUG-01', 'Stoneware mug', 'Kitchen', 14.90), (2, 'CUP-SET', 'Espresso cup set', 'Kitchen', 24.00),
    (3, 'POUR-01', 'Pour-over dripper', 'Coffee gear', 32.00), (4, 'GRIND-01', 'Hand grinder', 'Coffee gear', 89.00),
    (5, 'KETTLE-01', 'Gooseneck kettle', 'Coffee gear', 64.50), (6, 'SCALE-01', 'Brew scale', 'Coffee gear', 39.90),
    (7, 'BEAN-ETH', 'Ethiopia Yirgacheffe 250 g', 'Coffee beans', 12.50), (8, 'BEAN-COL', 'Colombia Huila 250 g', 'Coffee beans', 11.90),
    (9, 'BEAN-KEN', 'Kenya AA 250 g', 'Coffee beans', 13.90), (10, 'BEAN-DEC', 'Decaf Brazil 250 g', 'Coffee beans', 10.90),
    (11, 'SUB-MONTH', 'Coffee subscription (monthly)', 'Subscriptions', 29.00), (12, 'TEA-SEN', 'Sencha 100 g', 'Tea', 9.50),
    (13, 'TEA-EARL', 'Earl Grey 100 g', 'Tea', 8.90), (14, 'TEA-POT', 'Glass teapot', 'Tea', 27.00),
    (15, 'FILTER-100', 'Paper filters (100)', 'Accessories', 4.50), (16, 'TOTE-01', 'Canvas tote bag', 'Accessories', 16.00),
    (17, 'GIFT-25', 'Gift card 25 EUR', 'Gift cards', 25.00), (18, 'GIFT-50', 'Gift card 50 EUR', 'Gift cards', 50.00));

-- One row per visit with everything the two INSERTs need. Products are picked from a popularity-weighted list of indexes.
CREATE TEMPORARY TABLE shop_visits AS
WITH [7, 7, 7, 7, 8, 8, 8, 9, 9, 1, 1, 1, 3, 3, 4, 5, 6, 2, 10, 11, 11, 12, 13, 14, 15, 15, 15, 16, 17, 18] AS popular,
     (SELECT groupArray((sku, name, category, toFloat64(price), price)) FROM (SELECT * FROM shop_products ORDER BY i)) AS catalog
SELECT
    s,
    h,
    3000000 + s AS sid,
    3000000 + h % 7000 AS vid,
    toDateTime64(toStartOfHour(now()), 3, 'UTC') - toIntervalSecond(h % (30 * 86400)) AS start,
    [0, 0, 1, 1, 1, 2, 2, 3][1 + intDiv(h, 13) % 8] AS views,
    arrayMap(k -> catalog[popular[1 + cityHash64(s, k, 'view') % length(popular)]], range(1, views + 1)) AS viewed,
    views > 0 AND h % 100 < 10 AS carted,
    carted AND intDiv(h, 101) % 100 < 40 AS ordered,
    arrayDistinct(arrayMap(i -> popular[1 + cityHash64(s, i, 'cart') % length(popular)], range(1, 2 + intDiv(h, 7) % 3))) AS cart_idx,
    arrayMap(x -> (catalog[x], toUInt32(1 + (cityHash64(s, x, 'qty') % 5 = 0))), cart_idx) AS lines,
    round(arraySum(arrayMap(l -> l.1.4 * l.2, lines)), 2) AS subtotal,
    if(ordered AND cityHash64(s, 'discount') % 6 = 0, round(subtotal * 0.1, 2), 0) AS discount,
    if(subtotal - discount < 50, 4.90, 0) AS shipping,
    round(subtotal - discount + shipping, 2) AS revenue,
    round((subtotal - discount) * 19 / 119, 2) AS tax,
    concat('DS-', toString(100000 + s)) AS order_id,
    -- (channel, referrer_host, utm_source, utm_medium)
    [('direct', '', '', ''), ('direct', '', '', ''), ('search', 'google.com', '', ''), ('search', 'google.com', '', ''),
     ('search', 'google.com', '', ''), ('search', 'bing.com', '', ''), ('social', 'instagram.com', '', ''),
     ('social', 'pinterest.com', '', ''), ('campaign', '', 'newsletter', 'email'), ('campaign', '', 'google', 'cpc'),
     ('ai_assistant', 'chatgpt.com', 'chatgpt.com', ''), ('website', 'coffeeforum.example', '', '')][1 + h % 12] AS ch,
    [('/', 'Home'), ('/', 'Home'), ('/c/coffee-beans', 'Coffee beans'), ('/c/coffee-gear', 'Coffee gear'),
     ('/journal/pour-over-guide', 'The pour-over guide'), ('/c/tea', 'Tea')][1 + intDiv(h, 3) % 6] AS entry,
    ['DE', 'DE', 'DE', 'DE', 'AT', 'CH', 'NL', 'FR', 'US', 'GB'][1 + intDiv(h, 11) % 10] AS country,
    [('desktop', 'Windows', 'Chrome'), ('desktop', 'Mac', 'Safari'), ('desktop', 'Windows', 'Edge'),
     ('mobile', 'iOS', 'Mobile Safari'), ('mobile', 'iOS', 'Mobile Safari'), ('mobile', 'Android', 'Chrome Mobile'),
     ('tablet', 'iOS', 'Mobile Safari')][1 + intDiv(h, 17) % 7] AS dev,
    ['de-DE', 'de-DE', 'de-DE', 'en-US', 'en-GB', 'fr-FR', 'nl-NL'][1 + intDiv(h, 19) % 7] AS lang
FROM (SELECT number AS s, cityHash64(number, 'shop') AS h FROM numbers(16000))
-- weekday pattern and growth: fewer visits on weekends and further in the past
WHERE (toDayOfWeek(start) < 6 OR h % 3 = 0)
  AND (h % 100) < 60 + 40 * (1 - dateDiff('second', start, now64(3)) / (30 * 86400));

-- Events: (seconds after start, type, path, title, ecommerce part) per action.
INSERT INTO events (org_id, site_id, ts, event_id, session_id, visitor_id, type, url, path, host, title, referrer_host, channel,
                    utm_source, utm_medium, entry_path, country, device_type, os, browser, screen, language,
                    revenue, revenue_subtotal, revenue_tax, revenue_shipping, revenue_discount, order_id, currency)
SELECT 1, {site:UInt32}, start + toIntervalSecond(a.1),
    reinterpretAsUUID(concat(reinterpretAsString(cityHash64(sid, a.1, a.2)), reinterpretAsString(cityHash64(sid, a.2, a.1)))),
    sid, vid, a.2, concat('https://shop.adnek.example', a.3), a.3, 'shop.adnek.example', a.4, ch.2, ch.1, ch.3, ch.4, entry.1,
    country, dev.1, dev.2, dev.3, if(dev.1 = 'desktop', '1920x1080', '390x844'), lang,
    toDecimal64OrZero(toString(round(multiIf(a.2 = 'order', revenue, a.2 = 'cart_update', subtotal, 0), 2)), 4),
    toDecimal64OrZero(toString(round(if(a.2 = 'order', subtotal, 0), 2)), 4), toDecimal64OrZero(toString(round(if(a.2 = 'order', tax, 0), 2)), 4),
    toDecimal64OrZero(toString(round(if(a.2 = 'order', shipping, 0), 2)), 4), toDecimal64OrZero(toString(round(if(a.2 = 'order', discount, 0), 2)), 4),
    if(a.2 = 'order', order_id, ''), if(a.2 IN ('order', 'cart_update', 'product_view'), 'EUR', '')
FROM shop_visits
ARRAY JOIN arrayConcat(
    [(0, 'pageview', entry.1, entry.2)],
    arrayFlatten(arrayMap(k -> [(k * 45, 'pageview', concat('/p/', lower(viewed[k].1)), viewed[k].2),
                                (k * 45 + 1, 'product_view', concat('/p/', lower(viewed[k].1)), viewed[k].2)], range(1, views + 1))),
    if(carted, [(views * 45 + 40, 'cart_update', '/cart', 'Cart'), (views * 45 + 41, 'pageview', '/cart', 'Cart')], []),
    if(ordered, [(views * 45 + 120, 'pageview', '/checkout', 'Checkout'), (views * 45 + 300, 'order', '/checkout/thank-you', 'Thank you'),
                 (views * 45 + 301, 'pageview', '/checkout/thank-you', 'Thank you')], [])) AS a
SETTINGS insert_deduplicate = 0; -- a reload within the same hour writes identical blocks

-- Items: one row per product view, cart line and order line, at the time of its event.
INSERT INTO ecommerce_items (org_id, site_id, ts, event_id, session_id, kind, order_id, sku, name, category, price, quantity, currency)
SELECT 1, {site:UInt32}, start + toIntervalSecond(it.1),
    reinterpretAsUUID(concat(reinterpretAsString(cityHash64(sid, it.1, it.2)), reinterpretAsString(cityHash64(sid, it.2, it.1)))),
    sid, it.3, if(it.3 = 'order', order_id, ''), it.4.1, it.4.2, it.4.3, it.4.5, it.5, 'EUR'
FROM shop_visits
ARRAY JOIN arrayConcat(
    arrayMap(k -> (k * 45 + 1, 'product_view', 'view', viewed[k], toUInt32(0)), range(1, views + 1)),
    if(carted, arrayMap(l -> (views * 45 + 40, 'cart_update', 'cart', l.1, l.2), lines), []),
    if(ordered, arrayMap(l -> (views * 45 + 300, 'order', 'order', l.1, l.2), lines), [])) AS it
SETTINGS insert_deduplicate = 0;
