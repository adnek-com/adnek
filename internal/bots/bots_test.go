package bots

import (
	"encoding/json"
	"regexp"
	"testing"
)

// browsers are real visitors and must pass: desktop and mobile Chrome, Firefox, Safari, Edge, Samsung Internet,
// Opera, in-app browsers of social apps, webviews, CUBOT phones and a Safari Technology Preview.
var browsers = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/131.0.6778.73 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10.15; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (X11; Ubuntu; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (Android 14; Mobile; rv:133.0) Gecko/133.0 Firefox/133.0",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) FxiOS/133.0 Mobile/15E148 Safari/605.1.15",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (iPad; CPU OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Mobile/15E148 Safari/604.1",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Edg/131.0.0.0",
	"Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36 EdgA/131.0.0.0",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 EdgiOS/131.2903.68 Mobile/15E148 Safari/605.1.15",
	"Mozilla/5.0 (Linux; Android 14; SAMSUNG SM-S921B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/26.0 Chrome/122.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 OPR/115.0.0.0",
	"Mozilla/5.0 (Linux; Android 14; Pixel 8 Build/AP2A.240805.005; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/131.0.6778.39 Mobile Safari/537.36",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 [FBAN/FBIOS;FBAV/490.0.0.38.109;FBBV/658123456;FBDV/iPhone15,2;FBMD/iPhone;FBSN/iOS;FBSV/18.1;FBSS/3;FBCR/;FBID/phone;FBLC/de_DE;FBOP/80]",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 Instagram 357.0.0.25.101 (iPhone15,2; iOS 18_1; de_DE; de; scale=3.00; 1179x2556; 659812345)",
	"Mozilla/5.0 (Linux; Android 14; SM-S921B Build/UP1A.231005.007; wv) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/131.0.6778.39 Mobile Safari/537.36 [FB_IAB/FB4A;FBAV/490.0.0.50.109;]",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 LinkedInApp/9.30.1234",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148 musical_ly_37.5.0 JsSdk/2.0 NetType/WIFI Channel/App Store ByteLocale/de Region/DE",
	"Mozilla/5.0 (Linux; Android 10; CUBOT_X30) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Linux; Android 11; KINGKONG 7 Build/RP1A; CUBOT) AppleWebKit/537.36 Chrome/119.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Linux; Android 13; CUBOT P80) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15 Preview",
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 YaBrowser/24.12.0.0 Safari/537.36",
}

// knownBots are 50+ bot user agents with their category: the list and the heuristics together.
var knownBots = map[string]string{
	"": NoUA, " ": NoUA,
	"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": Search,
	"Mozilla/5.0 (Linux; Android 6.0.1; Nexus 5X Build/MMB29P) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.6778.69 Mobile Safari/537.36 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": Search,
	"Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)":                                                                                                   Search,
	"Mozilla/5.0 (compatible; YandexBot/3.0; +http://yandex.com/bots)":                                                                                                          Search,
	"Mozilla/5.0 (compatible; Baiduspider/2.0; +http://www.baidu.com/search/spider.html)":                                                                                       Search,
	"DuckDuckBot/1.1; (+http://duckduckgo.com/duckduckbot.html)":                                                                                                                Search,
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/13.1.1 Safari/605.1.15 (Applebot/0.1; +http://www.apple.com/go/applebot)": Search,
	"Mozilla/5.0 (compatible; Qwantify/2.4w; +https://www.qwant.com/)/2.4w":                                                                                                     Search,
	"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)":                                                                    AI,
	"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ChatGPT-User/1.0; +https://openai.com/bot":                                                                 AI,
	"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)":                                                                   AI,
	"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; PerplexityBot/1.0; +https://perplexity.ai/perplexitybot)":                                                   AI,
	"CCBot/2.0 (https://commoncrawl.org/faq/)":                                                                                                                                  AI,
	"Mozilla/5.0 (compatible; Bytespider; spider-feedback@bytedance.com)":                                                                                                       AI,
	"facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)":                                                                                                 Preview,
	"Twitterbot/1.0": Preview,
	"Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)":        Preview,
	"Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)": Preview,
	"WhatsApp/2.23.20.0 A":          Preview,
	"TelegramBot (like TwitterBot)": Preview,
	"LinkedInBot/1.0 (compatible; Mozilla/5.0; Apache-HttpClient +http://www.linkedin.com)":                                                               Preview,
	"Mozilla/5.0 (Windows NT 6.1; WOW64) AppleWebKit/534+ (KHTML, like Gecko) BingPreview/1.0b":                                                           Preview,
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko; Google Web Preview)":                                                          Preview,
	"Pinterestbot/1.0 (+http://www.pinterest.com/bot.html)":                                                                                               Preview,
	"Mozilla/5.0+(compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)":                                                                              Monitor,
	"Pingdom.com_bot_version_1.4_(http://www.pingdom.com/)":                                                                                               Monitor,
	"Mozilla/5.0 (Linux; Android 11; moto g power (2022)) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36 Chrome-Lighthouse": Monitor,
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/96.0.4664.45 Safari/537.36 PTST/211202.211915":                         Monitor,
	"Site24x7":                          Monitor,
	"StatusCake":                        Monitor,
	"sentry/8.22.0 (https://sentry.io)": Monitor,
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 HeadlessChrome/120.0.0.0 Safari/537.36":              Automation,
	"Mozilla/5.0 HeadlessChrome/131.0.0.0":                                                                   Automation,
	"Mozilla/5.0 (Unknown; Linux x86_64) AppleWebKit/538.1 (KHTML, like Gecko) PhantomJS/2.1.1 Safari/538.1": Automation,
	"curl/8.4.0":             Automation,
	"Wget/1.21.4":            Automation,
	"python-requests/2.31.0": Automation,
	"Go-http-client/1.1":     Automation,
	"okhttp/4.12.0":          Automation,
	"axios/1.6.2":            Automation,
	"node-fetch/1.0 (+https://github.com/bitinn/node-fetch)":                                    Automation,
	"Mozilla/5.0 (compatible; AhrefsBot/7.0; +http://ahrefs.com/robot/)":                        Crawler,
	"Mozilla/5.0 (compatible; SemrushBot/7~bl; +http://www.semrush.com/bot.html)":               Crawler,
	"Mozilla/5.0 (compatible; MJ12bot/v1.4.8; http://mj12bot.com/)":                             Crawler,
	"Mozilla/5.0 (compatible; DotBot/1.2; +https://opensiteexplorer.org/dotbot; help@moz.com)":  Crawler,
	"Mozilla/5.0 (compatible; SISTRIX Crawler; http://crawler.sistrix.net/)":                    Crawler,
	"Screaming Frog SEO Spider/19.4":                                                            Crawler,
	"Mozilla/5.0 (compatible; archive.org_bot +http://www.archive.org/details/archive.org_bot)": Crawler,
	"Feedly/1.0 (+http://www.feedly.com/fetcher.html; like FeedFetcher-Google)":                 Crawler,
	"Mozilla/5.0 zgrab/0.x": Crawler,
	"masscan/1.3 (https://github.com/robertdavidgraham/masscan)":                       Crawler,
	"Mozilla/5.0 (Windows NT 6.3;compatible; DVbot/1.0; +http://www.doubleverify.com)": Crawler,
	// Not in the list: the heuristics.
	"SomeNewThingBot/0.1":            Crawler,
	"acme-crawler/2.0":               Crawler,
	"FooSpider (+https://x.example)": Crawler,
}

func TestClassify(t *testing.T) {
	if len(knownBots) < 50 {
		t.Fatalf("fixture has %d bots, want at least 50", len(knownBots))
	}
	for ua, want := range knownBots {
		if got := Classify(ua); got != want {
			t.Errorf("Classify(%q) = %q, want %q", ua, got, want)
		}
	}
	for _, ua := range browsers {
		if got := Classify(ua); got != "" {
			t.Errorf("browser Classify(%q) = %q, want none", ua, got)
		}
	}
}

// TestList checks the vendored list: every pattern compiles in RE2, the trigram matcher agrees with running every
// pattern as a regexp, and every example user agent of the list is recognised.
func TestList(t *testing.T) {
	var entries []struct {
		Pattern   string   `json:"pattern"`
		Instances []string `json:"instances"`
	}
	if err := json.Unmarshal(listJSON, &entries); err != nil {
		t.Fatal(err)
	}
	res := make([]*regexp.Regexp, 0, len(entries))
	var instances []string
	for _, e := range entries {
		re, err := regexp.Compile(e.Pattern)
		if err != nil {
			t.Errorf("pattern %q: %v", e.Pattern, err)
			continue
		}
		res = append(res, re)
		instances = append(instances, e.Instances...)
	}
	m := list()
	t.Logf("%d patterns, %d indexed trigrams, %d without a literal, %d example user agents",
		len(entries), len(m.index), len(m.fallback), len(instances))
	if len(m.fallback) > 20 {
		t.Errorf("%d patterns run as regexps on every request; keep it small", len(m.fallback))
	}
	for _, ua := range append(instances, browsers...) {
		brute := false
		for _, re := range res {
			if re.MatchString(ua) {
				brute = true
				break
			}
		}
		if p, _ := m.match(ua); (p != nil) != brute {
			t.Errorf("matcher(%q) = %v, regexps = %v", ua, p != nil, brute)
		}
		if brute && Classify(ua) == "" {
			t.Errorf("Classify(%q) = none", ua)
		}
	}
}

func BenchmarkClassify(b *testing.B) {
	b.Run("browser", func(b *testing.B) {
		list()
		for i := range b.N {
			if Classify(browsers[i%len(browsers)]) != "" {
				b.Fatal("browser classified as bot")
			}
		}
	})
	b.Run("bot", func(b *testing.B) {
		uas := make([]string, 0, len(knownBots))
		for ua := range knownBots {
			uas = append(uas, ua)
		}
		list()
		for i := range b.N {
			Classify(uas[i%len(uas)])
		}
	})
}

func TestIdentify(t *testing.T) {
	for ua, want := range map[string][2]string{
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.2; +https://openai.com/gptbot)":                      {"GPTBot", AI},
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ChatGPT-User/1.0; +https://openai.com/bot":                   {"ChatGPT-User", AIUser},
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Perplexity-User/1.0; +https://perplexity.ai/perplexity-user)": {"Perplexity-User", AIUser},
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)":                     {"ClaudeBot", AI},
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)":                                                    {"Googlebot", Search},
		"curl/8.4.0": {"curl", Automation},
		"Mozilla/5.0 (X11; Linux x86_64) HeadlessChrome/120.0.0.0":       {"HeadlessChrome", Automation},
		"Mozilla/5.0 (compatible; SomeNewbot/0.1; +https://example.com)": {"SomeNewbot", Crawler},
		"": {"", NoUA},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36": {"", ""},
	} {
		if name, cat := Identify(ua); name != want[0] || cat != want[1] {
			t.Errorf("Identify(%q) = %q, %q, want %q, %q", ua, name, cat, want[0], want[1])
		}
		if want[1] == AIUser && Classify(ua) != AI {
			t.Errorf("Classify(%q) = %q, want ai", ua, Classify(ua))
		}
	}
}
