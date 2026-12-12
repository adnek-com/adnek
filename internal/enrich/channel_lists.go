package enrich

// Referrer classification lists. Keys are lowercase hosts without "www."; a key also
// matches its subdomains (l.facebook.com → facebook.com).
// ponytail: hand-picked lists; move to a versioned data file (or a re-implemented
// searchengine-and-social-list) when classification accuracy matters.

var aiHosts = map[string]bool{
	"chatgpt.com": true, "chat.openai.com": true, "claude.ai": true, "perplexity.ai": true,
	"gemini.google.com": true, "bard.google.com": true, "copilot.microsoft.com": true,
	"chat.mistral.ai": true, "meta.ai": true, "chat.deepseek.com": true, "grok.com": true,
	"you.com": true, "poe.com": true, "phind.com": true,
}

// aiSourceNames are bare utm_source values AI assistants use besides their host.
var aiSourceNames = map[string]bool{
	"chatgpt": true, "openai": true, "claude": true, "perplexity": true, "gemini": true,
	"copilot": true, "mistral": true, "deepseek": true, "grok": true,
}

var searchHosts = map[string]bool{
	"bing.com": true, "duckduckgo.com": true, "ecosia.org": true, "baidu.com": true,
	"startpage.com": true, "qwant.com": true, "search.brave.com": true, "ya.ru": true,
	"ask.com": true, "search.aol.com": true, "naver.com": true, "seznam.cz": true,
	"kagi.com": true, "mojeek.com": true,
}

// searchBrands match on any country TLD: google.de, google.co.uk, yahoo.co.jp, yandex.ru.
var searchBrands = map[string]bool{"google": true, "yahoo": true, "yandex": true}

var socialHosts = map[string]bool{
	"facebook.com": true, "fb.com": true, "instagram.com": true, "t.co": true, "x.com": true,
	"twitter.com": true, "linkedin.com": true, "lnkd.in": true, "reddit.com": true,
	"youtube.com": true, "youtu.be": true, "tiktok.com": true, "bsky.app": true,
	"threads.net": true, "threads.com": true, "xing.com": true, "news.ycombinator.com": true,
}

var socialBrands = map[string]bool{"pinterest": true}
