"""Offline tests of the generated client against a local fake server."""

import datetime
import email.utils
import http.server
import json
import logging
import os
import sys
import socket
import threading
import unittest
import unittest.mock
import urllib.request

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))

from arkism_client import RECALL_HEADER, ArkismClient, ArkismError, best_effort, remember_message, retry_after_seconds  # noqa: E402

SCOPE = {"workspace_id": "w", "project_id": "p"}


class FakeServer:
    """Answers queued (status, body, headers) replies in order; the last one repeats."""

    def __init__(self, replies):
        self.replies, self.calls = list(replies), []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def handle_one(self):
                size = int(self.headers.get("Content-Length") or 0)
                body = json.loads(self.rfile.read(size)) if size else None
                outer.calls.append((self.command, self.path, dict(self.headers), body))
                status, payload, headers = outer.replies[min(len(outer.calls), len(outer.replies)) - 1]
                raw = json.dumps(payload).encode() if payload is not None else b""
                self.send_response(status)
                for k, v in (headers or {}).items():
                    self.send_header(k, v)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

            do_GET = do_POST = handle_one

        self.httpd = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()
        self.url = "http://127.0.0.1:%d" % self.httpd.server_address[1]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


def dead_url():
    """The address of a server that is not running."""
    with socket.create_server(("127.0.0.1", 0)) as sock:
        return "http://127.0.0.1:%d" % sock.getsockname()[1]


class ClientTest(unittest.TestCase):
    def serve(self, replies):
        server = FakeServer(replies)
        self.addCleanup(server.close)
        return server

    def test_retries_429_and_503_with_retry_after_bounded(self):
        server = self.serve([(429, None, {"Retry-After": "2"}), (503, None, {"Retry-After": "120"}), (200, {"ok": True}, None)])
        waits = []
        client = ArkismClient(server.url, token="t", max_delay=5, sleep=waits.append)
        self.assertEqual(client.request("GET", "/v1/ping"), {"ok": True})
        self.assertEqual(waits, [2.0, 5])
        self.assertEqual(len(server.calls), 3)
        self.assertEqual(server.calls[0][2]["Authorization"], "Bearer t")

    def test_backoff_doubles_then_error_surfaces(self):
        server = self.serve([(503, {"code": "busy"}, None)])
        waits = []
        client = ArkismClient(server.url, retries=3, base_delay=0.01, sleep=waits.append)
        with self.assertRaises(ArkismError) as caught:
            client.request("GET", "/v1/ping")
        self.assertEqual((caught.exception.status, caught.exception.body), (503, {"code": "busy"}))
        self.assertEqual(waits, [0.01, 0.02, 0.04])
        self.assertEqual(len(server.calls), 4)

    def test_other_errors_and_zero_retries_are_not_retried(self):
        for status, retries in ((500, 2), (429, 0)):
            server = self.serve([(status, None, None)])
            client = ArkismClient(server.url, retries=retries, sleep=lambda s: self.fail("slept"))
            with self.assertRaises(ArkismError):
                client.request("GET", "/v1/ping")
            self.assertEqual(len(server.calls), 1)

    def test_post_is_retried_only_when_turned_away_or_opted_in(self):
        server = self.serve([(503, {"code": "dependency_unavailable"}, None)])
        with self.assertRaises(ArkismError):
            ArkismClient(server.url, sleep=lambda s: self.fail("slept")).request("POST", "/v1/capture", None, {})
        self.assertEqual(len(server.calls), 1)
        server = self.serve([(429, None, {"Retry-After": "1"}), (200, {"ok": True}, None)])
        self.assertEqual(ArkismClient(server.url, sleep=lambda s: None).request("POST", "/v1/capture", None, {}), {"ok": True})
        self.assertEqual(len(server.calls), 2)
        server = self.serve([(503, None, None), (200, {"ok": True}, None)])
        self.assertEqual(ArkismClient(server.url, retry_unsafe=True, sleep=lambda s: None).request("POST", "/v1/search", None, {}), {"ok": True})
        self.assertEqual(len(server.calls), 2)

    def test_a_read_sent_as_post_is_retried(self):
        server = self.serve([(503, {"code": "dependency_unavailable"}, None), (200, {"items": []}, None)])
        self.assertEqual(ArkismClient(server.url, sleep=lambda s: None).recall(SCOPE, "q"), {"items": []})
        self.assertEqual(len(server.calls), 2)

    def test_an_error_names_the_reason(self):
        server = self.serve([(400, {"code": "invalid_request", "detail": "limit: use 1 to 100"}, None), (502, None, None)])
        client = ArkismClient(server.url)
        for text in ("arkism api 400: invalid_request: limit: use 1 to 100", "arkism api 502"):
            with self.assertRaises(ArkismError) as caught:
                client.request("GET", "/v1/ping")
            self.assertEqual(str(caught.exception), text)

    def test_no_answer_is_an_arkism_error(self):
        with self.assertRaises(ArkismError) as caught:
            ArkismClient(dead_url(), token="secret").request("GET", "/v1/ping")
        self.assertEqual((caught.exception.status, caught.exception.body["code"]), (0, "network_error"))
        self.assertTrue(str(caught.exception).startswith("arkism api did not answer: network_error: ConnectionRefusedError"))
        self.assertNotIn("secret", str(caught.exception))
        with socket.create_server(("127.0.0.1", 0)) as silent:  # accepts and never answers
            with self.assertRaises(ArkismError) as caught:
                ArkismClient("http://127.0.0.1:%d" % silent.getsockname()[1], timeout=0.2).request("GET", "/v1/ping")
        self.assertEqual(str(caught.exception), "arkism api did not answer: timeout: no answer within 0.2 s")

    def test_waits_longer_than_the_server_unless_told_otherwise(self):
        server, waits, send = self.serve([(200, {"text": "ok"}, None)]), [], urllib.request.OpenerDirector.open

        def urlopen(opener, req, timeout):
            waits.append(timeout)
            return send(opener, server.url + "/", timeout=timeout)  # what is sent does not matter here

        with unittest.mock.patch("urllib.request.OpenerDirector.open", urlopen):
            for client in (ArkismClient(server.url), ArkismClient(server.url, timeout=5)):
                client.reflect(SCOPE, "why?")
                client.request("GET", "/v1/ping")
            client = ArkismClient(server.url)
            client.request("POST", "/v1/files/memories", None, {"data": "a" * (80 << 20)})
            client.request("POST", "/v1/files/memories/batch", form=[("metadata", {}, True), ("file", b"a" * (1 << 20), False)])
            client.post_v1_spaces_by_workspace_by_project_rename("w", "p", {})
            client.request("GET", "/v1/spaces/exports/j1/download")
            ArkismClient(server.url, timeout=None).request("GET", "/v1/ping")
            ArkismClient(server.url, timeout=5).request("POST", "/v1/files/memories", None, {"data": "a" * (1 << 20)})
        # The server works up to 45 s on a call and 10 minutes on a whole space, and takes a body at 16 KB a second.
        self.assertEqual(waits[:4], [60, 60, 5, 5])
        self.assertGreaterEqual(waits[4], 60 + 15 + (80 << 20) / (16 << 10))
        self.assertTrue(60 + 15 + 64 <= waits[5] < 60 + 15 + 70, waits[5])
        self.assertEqual(waits[6:], [610, 610, None, 5])

    def test_an_answer_before_the_whole_body_is_read(self):
        """The server may turn a large body away in the middle and close; its answer counts, not the broken connection."""
        busy = b'HTTP/1.1 503 Busy\r\nRetry-After: 1\r\nContent-Length: 34\r\nConnection: close\r\n\r\n{"code":"too_many_large_requests"}'
        for replies, want in (([busy, b"HTTP/1.1 200 OK\r\nContent-Length: 11\r\n\r\n{\"ok\":true}"], {"ok": True}),
                              ([busy], (503, "too_many_large_requests")), ([b""], (0, "network_error"))):
            with self.subTest(want=want), socket.create_server(("127.0.0.1", 0)) as listener:
                waits = []

                def serve():
                    for reply in replies:
                        conn = listener.accept()[0]
                        with conn:
                            conn.recv(1000)  # and most of the body is still on its way
                            conn.sendall(reply)

                server = threading.Thread(target=serve, daemon=True)
                server.start()
                client = ArkismClient("http://127.0.0.1:%d" % listener.getsockname()[1], retries=len(replies) - 1, sleep=waits.append)
                try:
                    got = client.request("POST", "/v1/files/memories", None, {"data": "a" * (32 << 20)})
                except ArkismError as err:
                    got = (err.status, err.body["code"])
                server.join(10)
                self.assertEqual((got, waits), (want, [1.0] * (len(replies) - 1)))

    def test_best_effort_logs_or_raises(self):
        client = ArkismClient(dead_url())
        log = logging.getLogger("best-effort-test")
        with self.assertLogs(log, "WARNING") as logs:
            self.assertEqual(best_effort(lambda: client.recall_text(SCOPE, "q"), "", log, "recall"), "")
        self.assertIn("recall failed, going on without it: arkism api did not answer", logs.output[0])
        with self.assertRaises(ArkismError):
            best_effort(lambda: client.recall_text(SCOPE, "q"), "", log, "recall", strict=True)
        with self.assertRaises(ZeroDivisionError):  # a programming error is never hidden
            best_effort(lambda: 1 // 0, "", log, "recall")

    def test_retry_after_reads_seconds_and_dates(self):
        now = datetime.datetime(2026, 1, 1, tzinfo=datetime.timezone.utc)
        later = email.utils.format_datetime(now + datetime.timedelta(seconds=4), usegmt=True)
        self.assertEqual(retry_after_seconds("3"), 3.0)
        self.assertEqual(retry_after_seconds(later, now=now), 4.0)
        self.assertIsNone(retry_after_seconds("soon"))
        self.assertIsNone(retry_after_seconds(None))

    def test_helpers_send_documented_bodies(self):
        server = self.serve([(200, {"items": []}, None)])
        client = ArkismClient(server.url)
        client.recall(SCOPE, "deploy steps", limit=5)
        client.reflect(SCOPE, "why?", max_tokens=100)
        client.remember(SCOPE, "Run staging first", kind="procedural", session_id="s1")
        self.assertEqual(server.calls[0][1:4:2], ("/v1/search", {"limit": 5, "scope": SCOPE, "query": "deploy steps"}))
        self.assertEqual(server.calls[1][1:4:2], ("/v1/reflect", {"max_tokens": 100, "scope": SCOPE, "query": "why?"}))
        _, path, _, capture = server.calls[2]
        self.assertEqual(path, "/v1/capture")
        self.assertTrue(capture["event"]["id"].startswith("sdk:"))
        self.assertEqual((capture["event"]["type"], capture["event"]["session_id"]), ("turn_completed", "s1"))
        self.assertTrue(capture["event"]["occurred_at"].endswith("Z"))
        claim = capture["claims"][0]
        self.assertEqual((claim["kind"], claim["text"], claim["basis"]), ("procedural", "Run staging first", "inferred"))

    def test_token_is_cleaned_and_never_repeated(self):
        server = self.serve([(200, {}, None)])
        ArkismClient(server.url, token="secret-token\r\n").request("GET", "/v1/ping")
        self.assertEqual(server.calls[0][2]["Authorization"], "Bearer secret-token")
        for bad in ("secret\ntoken", "secret token", "secret\u00e9"):
            with self.assertRaises(ValueError) as caught:
                ArkismClient(server.url, token=bad)
            self.assertNotIn("secret", str(caught.exception))
        later = ArkismClient(server.url, headers={"X-Key": "secret\nkey"})
        with self.assertRaisesRegex(ValueError, "the X-Key header") as caught:
            later.request("GET", "/v1/ping")
        self.assertNotIn("secret", str(caught.exception))
        later = ArkismClient(server.url)
        later.token = "new-token\n"
        later.request("GET", "/v1/ping")
        self.assertEqual(server.calls[1][2]["Authorization"], "Bearer new-token")

    def test_remember_text_reports_the_outcome(self):
        server = self.serve([(200, {"items": [{"status": "rejected", "reason": "secret_detected"}]}, None)])
        self.assertEqual(ArkismClient(server.url).remember_text(SCOPE, "x"), "Not saved: Arkism refused it (secret_detected).")
        for status, start in (("accepted", "Saved;"), ("candidate", "Saved as a candidate"), ("merged", "Nothing new was saved")):
            self.assertTrue(remember_message({"items": [{"status": status, "reason": "r"}]}).startswith(start))
        self.assertIn("waits for a person", remember_message({"items": [{"status": "merged", "reason": "review_required:credential"}]}))
        for empty in (None, {}, {"items": []}):
            self.assertTrue(remember_message(empty).startswith("Not saved"))

    def test_remember_is_an_order_only_when_the_user_asked(self):
        server = self.serve([(200, {"items": []}, None)])
        client = ArkismClient(server.url)
        client.remember(SCOPE, "Allergic to peanuts", basis="explicit_user")
        client.remember(SCOPE, "Meetings are on Tuesday", user_request=True)
        sent = [(c["event"]["type"], c["claims"][0]["basis"], c["generator"]["pipeline_version"]) for c in (call[3] for call in server.calls)]
        self.assertEqual(sent, [("turn_completed", "explicit_user", "sdk-v2"), ("explicit_remember", "explicit_user", "sdk-v2")])

    def test_recall_text_and_capture_text(self):
        hits = {"items": [{"kind": "procedural", "text": "Run staging first"}, {"kind": "semantic"}]}
        server = self.serve([(200, hits, None), (200, {"items": []}, None)])
        client = ArkismClient(server.url)
        self.assertEqual(client.recall_text(SCOPE, "deploy", limit=3), RECALL_HEADER + "\n- [procedural] Run staging first")
        self.assertEqual(client.recall_text(SCOPE, "nothing"), "")
        client.capture_text(SCOPE, "user: hi", document_id="s1", context="chat")
        client.capture_text(SCOPE, "plain")
        self.assertEqual(server.calls[0][3], {"limit": 3, "scope": SCOPE, "query": "deploy"})
        self.assertEqual(server.calls[2][1:4:2], ("/v1/memories/ingest", {"scope": SCOPE, "async": True, "items": [
            {"content": "user: hi", "context": "chat", "document_id": "s1", "update_mode": "append"}]}))
        self.assertEqual(server.calls[3][3]["items"], [{"content": "plain"}])

    def test_pages_follow_cursor(self):
        seen = []

        def page(cursor):
            seen.append(cursor)
            return {"c2": {"items": [3], "next_cursor": None}, "c1": {"items": [2], "next_cursor": "c2"}}.get(cursor, {"items": [1], "next_cursor": "c1"})

        client = ArkismClient("http://127.0.0.1:1")
        self.assertEqual(list(client.pages(page)), [1, 2, 3])
        self.assertEqual(seen, [None, "c1", "c2"])
        self.assertEqual(list(client.pages(page, max_pages=2)), [1, 2])

    def test_generated_method_builds_query(self):
        server = self.serve([(200, {"items": [], "next_cursor": None}, None)])
        ArkismClient(server.url).get_v1_memories({"workspace_id": "w s", "project_id": "p", "limit": 2})
        self.assertEqual(server.calls[0][1], "/v1/memories?workspace_id=w+s&project_id=p&limit=2")


    def test_routes_that_need_a_body_or_scope_take_one(self):
        server = self.serve([(200, {}, None)])
        client = ArkismClient(server.url)
        client.post_v1_prompts({"scope": SCOPE, "prompt": {"title": "t"}})
        client.get_v1_prompts(SCOPE)
        self.assertEqual(server.calls[0][3], {"scope": SCOPE, "prompt": {"title": "t"}})
        self.assertEqual(server.calls[1][1], "/v1/prompts?workspace_id=w&project_id=p")

    def test_get_profile_builds_query(self):
        server = self.serve([(200, {"sections": [], "text": ""}, None), (200, {"sections": [], "text": ""}, None)])
        client = ArkismClient(server.url)
        client.get_profile({"workspace_id": "w", "project_id": "p"})
        client.get_profile({"workspace_id": "w", "project_id": "p"}, max_tokens=300, project_key="billing", include_private=True, include_sections=False)
        self.assertEqual(server.calls[0][1], "/v1/profile?workspace_id=w&project_id=p")
        self.assertEqual(server.calls[1][1], "/v1/profile?workspace_id=w&project_id=p&max_tokens=300&project_key=billing&include_private=true&include_sections=false")

if __name__ == "__main__":
    unittest.main()
