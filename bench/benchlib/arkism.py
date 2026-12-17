"""Thin REST client for the parts of the Arkism API a benchmark run uses.

Every call goes through the public HTTP API, the same path an app or agent uses:
text ingest (POST /v1/memories/ingest), candidate review (review_batch), search
(POST /v1/search, the request the MCP recall tool sends) and token counting.
"""
import json
import time
import urllib.error
import urllib.parse
import urllib.request


class ArkismError(RuntimeError):
    def __init__(self, status, body):
        super().__init__(f"HTTP {status}: {body[:300]}")
        self.status = status
        self.body = body


class Client:
    def __init__(self, url, token, workspace="default", project="default", timeout=120, retries=4):
        self.url = url.rstrip("/")
        self.token = token
        self.workspace = workspace
        self.project = project
        self.timeout = timeout
        self.retries = retries

    def scope(self, user):
        return {"workspace_id": self.workspace, "project_id": self.project, "user_id": user}

    def request(self, method, path, body=None, query=None):
        url = self.url + path
        if query:
            url += "?" + urllib.parse.urlencode(query)
        data = None if body is None else json.dumps(body).encode()
        for attempt in range(self.retries + 1):
            req = urllib.request.Request(url, data=data, method=method)
            req.add_header("Authorization", "Bearer " + self.token)
            if data is not None:
                req.add_header("Content-Type", "application/json")
            try:
                with urllib.request.urlopen(req, timeout=self.timeout) as r:
                    raw = r.read()
                return json.loads(raw) if raw else {}
            except urllib.error.HTTPError as e:
                text = e.read().decode("utf-8", "replace")
                if e.code not in (429, 502, 503, 504) or attempt == self.retries:
                    raise ArkismError(e.code, text) from None
            except (urllib.error.URLError, TimeoutError, ConnectionError):
                if attempt == self.retries:
                    raise
            time.sleep(min(30, 2 ** attempt))
        raise AssertionError("unreachable")

    # Space settings -----------------------------------------------------------------
    def patch_space_config(self, settings):
        path = f"/v1/spaces/{self.workspace}/{self.project}/config"
        current = self.request("GET", path)
        want = {k: v for k, v in settings.items() if current.get("config", {}).get(k) != v}
        if not want:
            return current
        return self.request("PATCH", path, {"expected_revision": current.get("revision", 0), **want})

    # Ingest and review --------------------------------------------------------------
    def ingest(self, user, items):
        """POST /v1/memories/ingest in batches of 16 with async: every item is queued as a job, so a
        long history never runs into the request timeout; returns every per-item result. Items carry a
        document_id, so a retried batch re-extracts nothing."""
        results = []
        for i in range(0, len(items), 16):
            res = self.request("POST", "/v1/memories/ingest", {"scope": self.scope(user), "items": items[i:i + 16], "async": True})
            results.extend(res.get("items", []))
        return results

    def job(self, user, job_id):
        return self.request("GET", f"/v1/files/memories/jobs/{job_id}", query=self.scope(user))

    def candidates(self, user, status="candidate"):
        out, cursor = [], None
        while True:
            q = {**self.scope(user), "status": status, "limit": 100}
            if cursor:
                q["cursor"] = cursor
            page = self.request("GET", "/v1/memory_candidates", query=q)
            out.extend(page.get("items", []))
            cursor = page.get("next_cursor")
            if not cursor:
                return out

    def approve(self, user, candidates):
        """Approves candidates 20 at a time. Returns (approved ids, failed count)."""
        approved, failed = [], 0
        for i in range(0, len(candidates), 20):
            batch = [{"id": c["id"], "expected_revision": c["revision"], "action": "approve"} for c in candidates[i:i + 20]]
            res = self.request("POST", "/v1/memory_candidates/review_batch", {"scope": self.scope(user), "items": batch})
            for item in res.get("items", []):
                if item.get("status") == 200:
                    approved.append((item.get("record") or {}).get("id"))
                else:
                    failed += 1
        return approved, failed

    # Recall ---------------------------------------------------------------------------
    def search(self, user, query, **options):
        body = {"scope": self.scope(user), "query": query[:1000], "purpose": "answer", "destination": "internal"}
        body.update(options)
        started = time.perf_counter()
        res = self.request("POST", "/v1/search", body)
        return res, (time.perf_counter() - started) * 1000

    def count_tokens(self, user, text, encoding="cl100k_base"):
        total = 0
        for i in range(0, len(text), 60000):
            res = self.request("POST", "/v1/context/tokens", {"scope": self.scope(user), "text": text[i:i + 60000], "token_encoding": encoding})
            total += int(res.get("tokens", 0))
        return total

    def embedding_backlog(self, user):
        """Embedding jobs of the scope still waiting or running (GET /metrics, store.embedding_jobs)."""
        store = self.request("GET", "/metrics", query=self.scope(user)).get("store", {})
        jobs = store.get("embedding_jobs", {})
        return sum(int((jobs.get(k) or {}).get("count", 0)) for k in ("pending", "retry", "running"))

    def wait_embedded(self, user, timeout=3600):
        """Waits until the worker has embedded every approved memory of the scope."""
        deadline = time.time() + timeout
        while time.time() < deadline:
            if self.embedding_backlog(user) == 0:
                return True
            time.sleep(2)
        return False
