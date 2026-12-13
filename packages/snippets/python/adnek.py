"""Reports exceptions of a Python web app to adnek (POST /api/v1/ingest/events with a secret ingest token).

Standard library only; copy this file into your project. MIT licence.

    adnek = Adnek("https://analytics.example.com", os.environ["ADNEK_TOKEN"], site=1,
                  release=os.environ.get("GIT_SHA"), env="production")
    app = adnek.wsgi(app)   # Flask, Django (WSGI)
    app = adnek.asgi(app)   # FastAPI, Starlette, Django (ASGI)
    adnek.capture_exception(exc, handled=True, props={"job": "import"})  # by hand

Events are sent from a background thread in batches of up to 50 with a 2 s timeout; 429, 5xx and network errors are
retried three times, a 400 drops only the invalid events, a 413 splits the batch. Capturing never raises and never
blocks the request.
"""

import atexit
import json
import queue
import socket
import threading
import time
import traceback
import urllib.error
import urllib.request
import uuid


def _cut(s, n):
    return s if len(s) <= n else s[:n]


class Adnek:
    def __init__(self, endpoint, token, site, release=None, env=None, trust_proxy=False, url=None,
                 flush_interval=1.0):
        self.api = endpoint.rstrip("/") + "/api/v1/ingest/events"
        self.token, self.site = token, site
        self.release = release and _cut(release, 64)
        self.env = env and _cut(env.lower(), 32)
        # Behind your own proxy: the visitor IP is the X-Forwarded-For entry it appended (the rightmost; entries to its
        # left come from the client and can be forged). A number counts proxies that append, e.g. 2 for CDN + balancer.
        self.trust_proxy = trust_proxy
        self.url = url or "http://%s/" % socket.gethostname().lower()  # errors outside a request
        self.flush_interval = flush_interval
        self._queue = queue.Queue(maxsize=1000)  # full (endpoint down): new events are dropped
        threading.Thread(target=self._run, daemon=True).start()
        atexit.register(self.flush)

    def capture_exception(self, exc, *, environ=None, scope=None, handled=True, route=None, props=None):
        """Queues exc. environ (WSGI) or scope (ASGI) adds the request URL without query, the visitor's IP and
        User-Agent, so the error joins their visit. props: context, never personal data."""
        try:
            p = {k: _cut(str(v), 256) for k, v in list((props or {}).items())[:28] if v is not None}
            p["message"] = _cut(str(exc), 256)
            p["fatal"] = "0" if handled else "1"
            name = type(exc).__qualname__
            if type(exc).__module__ not in ("builtins", "__main__"):
                name = type(exc).__module__ + "." + name
            # Python prints the innermost frame last: keep the end of a long traceback.
            stack = "".join(traceback.format_exception(type(exc), exc, exc.__traceback__))[-16384:]
            ev = {"site": self.site, "type": "exception", "name": _cut(name, 200), "props": p, "stack": stack,
                  "url": self.url, "release": self.release, "env": self.env, "route": route and _cut(route, 200),
                  "ts": int(time.time() * 1000), "eid": str(uuid.uuid4())}  # eid: kept across retries, stored once
            ev.update(self._request(environ, scope))
            self._queue.put_nowait({k: v for k, v in ev.items() if v is not None})
        except Exception:  # never break the app
            pass

    def _request(self, environ, scope):
        if environ is not None:
            h = lambda k: environ.get("HTTP_" + k)  # noqa: E731
            scheme, host = environ.get("wsgi.url_scheme", "http"), h("HOST") or environ.get("SERVER_NAME")
            path, ip = environ.get("SCRIPT_NAME", "") + environ.get("PATH_INFO", ""), environ.get("REMOTE_ADDR")
        elif scope is not None and scope.get("type") in ("http", "websocket"):
            headers = {}
            for k, v in scope.get("headers", []):
                k = k.decode("latin-1").lower()
                headers[k] = headers[k] + "," + v.decode("latin-1") if k in headers else v.decode("latin-1")
            h = lambda k: headers.get(k.lower().replace("_", "-"))  # noqa: E731
            scheme, host = scope.get("scheme", "http"), h("HOST")
            # The ASGI spec has path include root_path; older servers send it without.
            root, path, ip = scope.get("root_path", ""), scope.get("path", ""), (scope.get("client") or [None])[0]
            path = path if path.startswith(root) else root + path
        else:
            return {}
        fwd = [s.strip() for s in (h("X_FORWARDED_FOR") or "").split(",") if s.strip()]
        if self.trust_proxy and fwd:
            ip = fwd[max(0, len(fwd) - int(self.trust_proxy))]  # True counts as 1
        out = {"ip": ip, "ua": h("USER_AGENT")}
        if host:
            out["url"] = _cut("%s://%s%s" % (scheme, host, path), 2048)
        if h("DNT") == "1" or h("SEC_GPC") == "1":
            out["dnt"] = True  # honoured as in the browser
        return out

    def wsgi(self, app):
        """WSGI middleware: reports exceptions of app as unhandled and re-raises them.
        ponytail: errors while the response body is iterated are not seen; wrap the iterable if you stream."""
        def middleware(environ, start_response):
            try:
                return app(environ, start_response)
            except Exception as exc:
                self.capture_exception(exc, environ=environ, handled=False)
                raise
        return middleware

    def asgi(self, app):
        """ASGI middleware: reports exceptions of app as unhandled and re-raises them."""
        async def middleware(scope, receive, send):
            try:
                await app(scope, receive, send)
            except Exception as exc:
                self.capture_exception(exc, scope=scope, handled=False)
                raise
        return middleware

    def flush(self, timeout=10.0):
        """Waits until what is queued has been sent or given up, at most timeout seconds."""
        done = threading.Event()
        try:
            self._queue.put(done, timeout=timeout)
        except queue.Full:
            return
        done.wait(timeout)

    def _run(self):
        batch, deadline = [], None
        while True:
            try:
                item = self._queue.get(timeout=None if deadline is None else max(0, deadline - time.monotonic()))
            except queue.Empty:
                item = None
            if isinstance(item, dict):
                batch.append(item)
                deadline = deadline or time.monotonic() + self.flush_interval
                if len(batch) < 50:
                    continue
            while batch:
                self._post(batch[:50])
                batch = batch[50:]
            deadline = None
            if isinstance(item, threading.Event):
                item.set()

    def _post(self, batch):
        attempt = 0
        while batch and attempt <= 3:
            wait = 2 ** attempt
            req = urllib.request.Request(self.api, data=json.dumps(batch).encode(), method="POST", headers={
                "Authorization": "Bearer " + self.token, "Content-Type": "application/json"})
            try:
                with urllib.request.urlopen(req, timeout=2):
                    return  # 202
            except urllib.error.HTTPError as e:
                if e.code == 400:
                    try:
                        bad = {i.get("index") for i in json.loads(e.read()).get("invalid", [])}
                    except Exception:
                        bad = set()
                    rest = [ev for i, ev in enumerate(batch) if i not in bad]
                    if len(rest) == len(batch):
                        return
                    batch = rest
                    continue
                if e.code == 413 and len(batch) > 1:  # too large: each half (one event still too large is dropped)
                    self._post(batch[:len(batch) // 2])
                    self._post(batch[len(batch) // 2:])
                    return
                if e.code != 429 and e.code < 500:
                    return  # 401, 413 of one event: dropped
                ra = e.headers.get("Retry-After", "")
                if ra.isdigit():
                    wait = min(int(ra), 60)
            except Exception:
                pass  # network error or timeout: retried
            attempt += 1
            if attempt <= 3:
                time.sleep(wait)
