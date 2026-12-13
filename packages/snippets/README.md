# Backend error tracking snippets

Self-contained files that report server exceptions to adnek's ingest endpoint
(`POST /api/v1/ingest/events`, `Authorization: Bearer <secret ingest token>`), for stacks without a package of their
own. Copy the file into your project; standard library only. For Node.js use [`@adnek/node`](../node/).

| Stack              | File                               | Hooks                                                                                       | Self-test                                    |
| ------------------ | ---------------------------------- | ------------------------------------------------------------------------------------------- | -------------------------------------------- |
| Go `net/http`      | [go/adnek.go](go/adnek.go)         | `Middleware` (recover, `debug.Stack()`, re-panics), `Capture`                               | `cd go && go test ./...`                     |
| Python WSGI / ASGI | [python/adnek.py](python/adnek.py) | `wsgi(app)`, `asgi(app)` (`traceback`), `capture_exception`                                 | `cd python && python -m unittest test_adnek` |
| PHP                | [php/adnek.php](php/adnek.php)     | `set_exception_handler`, `register_shutdown_function` + `error_get_last()`, `adnek_capture` | `cd php && php test.php` (curl extension)    |

Each one sends the error type, message (256 characters), stack (16 KiB), the request URL without query string, the
route where the framework knows it, the visitor's IP and User-Agent (so the error joins their visit; behind your own
proxy opt in to the `X-Forwarded-For` entry it appended, the rightmost, or give the number of proxies that append),
`dnt` for visitors who send `DNT: 1` or `Sec-GPC: 1`, release and environment. Never
request bodies, cookies or other headers. Go and Python send from the background in batches of up to 50 with a 2 s
timeout and retry `429`/`5xx` three times; PHP sends one batch per request at shutdown, after the response where
`fastcgi_finish_request()` exists. All drop only the invalid events of a `400`, split a batch that gets `413` in
halves (a single event that is still too large is dropped) and never throw into the app. Each event carries a random
id (`eid`) that stays the same in retries, so the server stores it once.

Licence: MIT ([LICENSE](LICENSE)).
