"""Self-test: python -m unittest test_adnek (a local HTTP server plays the ingest endpoint)."""

import asyncio
import json
import threading
import unittest
import uuid
from http.server import BaseHTTPRequestHandler, HTTPServer

from adnek import Adnek

got, replies = [], []


class Ingest(BaseHTTPRequestHandler):
    def do_POST(self):
        body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        got.append((self.path, self.headers["Authorization"], body))
        status, payload = replies.pop(0) if replies else (202, b"")
        self.send_response(status)
        self.send_header("Retry-After", "0")
        self.end_headers()
        self.wfile.write(payload)

    def log_message(self, *args):
        pass


class AdnekTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.server = HTTPServer(("127.0.0.1", 0), Ingest)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.endpoint = "http://127.0.0.1:%d/" % cls.server.server_port

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()

    def setUp(self):
        got.clear()
        replies.clear()
        self.adnek = Adnek(self.endpoint, "adks_test", 7, release="v1", env="Production", flush_interval=0.05)

    def test_wsgi_reports_and_reraises(self):
        def app(environ, start_response):
            raise KeyError("user_id")

        environ = {"wsgi.url_scheme": "https", "HTTP_HOST": "shop.example.com", "PATH_INFO": "/users/42",
                   "QUERY_STRING": "token=secret", "REMOTE_ADDR": "203.0.113.9", "HTTP_USER_AGENT": "UA test",
                   "HTTP_X_FORWARDED_FOR": "198.51.100.1", "HTTP_COOKIE": "sid=1"}
        with self.assertRaises(KeyError):
            self.adnek.wsgi(app)(environ, None)
        self.adnek.flush()
        path, auth, [ev] = got[0]
        self.assertEqual((path, auth), ("/api/v1/ingest/events", "Bearer adks_test"))
        self.assertEqual(ev["name"], "KeyError")
        self.assertEqual(ev["url"], "https://shop.example.com/users/42")
        self.assertEqual((ev["ip"], ev["ua"], ev["release"], ev["env"]), ("203.0.113.9", "UA test", "v1", "production"))
        self.assertEqual(ev["props"], {"message": "'user_id'", "fatal": "1"})
        self.assertIn("Traceback (most recent call last)", ev["stack"])
        self.assertNotIn("sid=1", json.dumps(ev))

    def test_asgi_with_proxy_and_dnt(self):
        self.adnek.trust_proxy = True

        async def app(scope, receive, send):
            raise ValueError("bad id")

        scope = {"type": "http", "scheme": "http", "path": "/items/9", "client": ("10.0.0.2", 5000),
                 "headers": [(b"host", b"api.example.com"), (b"x-forwarded-for", b"203.0.113.66, 198.51.100.1"),
                             (b"dnt", b"1")]}
        with self.assertRaises(ValueError):
            asyncio.run(self.adnek.asgi(app)(scope, None, None))
        self.adnek.flush()
        ev = got[0][2][0]
        self.assertEqual((ev["ip"], ev["dnt"], ev["url"]), ("198.51.100.1", True, "http://api.example.com/items/9"))

    def test_asgi_url_with_root_path(self):
        for path in ("/api/items/9", "/items/9"):  # path with root_path (the ASGI spec), path without (older servers)
            scope = {"type": "http", "root_path": "/api", "path": path, "headers": [(b"host", b"a.example.com")]}
            self.adnek.capture_exception(RuntimeError(path), scope=scope)
        self.adnek.flush()
        urls = [ev["url"] for _, _, body in got for ev in body]
        self.assertEqual(urls, ["http://a.example.com/api/items/9", "http://a.example.com/api/items/9"])

    def test_trusted_proxies_count_from_the_right(self):
        self.adnek.trust_proxy = 2  # CDN + load balancer
        for fwd in ("203.0.113.66, 198.51.100.7, 10.0.0.1", "198.51.100.8"):
            self.adnek.capture_exception(RuntimeError(fwd), environ={
                "HTTP_HOST": "a.example.com", "REMOTE_ADDR": "10.0.0.2", "HTTP_X_FORWARDED_FOR": fwd})
        scope = {"type": "http", "path": "/", "client": ("10.0.0.2", 1), "headers": [
            (b"x-forwarded-for", b"203.0.113.66, 198.51.100.9"), (b"x-forwarded-for", b"10.0.0.1")]}
        self.adnek.capture_exception(RuntimeError("asgi"), scope=scope)
        self.adnek.flush()
        ips = [ev["ip"] for _, _, body in got for ev in body]
        self.assertEqual(ips, ["198.51.100.7", "198.51.100.8", "198.51.100.9"])

    def test_batches_retries_and_drops_invalid(self):
        replies.extend([(503, b""), (400, b'{"invalid":[{"index":0,"detail":"bad"}]}')])
        for m in ("a", "b"):
            try:
                raise RuntimeError(m)
            except RuntimeError as exc:
                self.adnek.capture_exception(exc, props={"job": "import"})
        self.adnek.flush()
        sent = [[ev["props"]["message"] for ev in body] for _, _, body in got]
        self.assertEqual(sent, [["a", "b"], ["a", "b"], ["b"]])
        self.assertEqual(got[2][2][0]["props"], {"job": "import", "message": "b", "fatal": "0"})
        # each event has its own UUID v4, the same in every retry, so the server stores it once
        eids = [[ev["eid"] for ev in body] for _, _, body in got]
        self.assertEqual(uuid.UUID(eids[0][0]).version, 4)
        self.assertNotEqual(eids[0][0], eids[0][1])
        self.assertEqual(eids, [eids[0], eids[0], eids[0][1:]])

    def test_too_large_splits_the_batch(self):
        replies.extend([(413, b""), (413, b"")])
        for m in ("a", "b", "c"):
            self.adnek.capture_exception(RuntimeError(m))
        self.adnek.flush()
        # 413 for all three, 413 for "a" alone (dropped), then "b" and "c" accepted.
        sent = [[ev["props"]["message"] for ev in body] for _, _, body in got]
        self.assertEqual(sent, [["a", "b", "c"], ["a"], ["b", "c"]])

    def test_never_raises_when_unreachable(self):
        adnek = Adnek("http://127.0.0.1:1", "t", 7)
        adnek._post = lambda batch: None  # skip the retry waits
        adnek.capture_exception(object())  # not even an exception
        adnek.flush(1)


if __name__ == "__main__":
    unittest.main()
