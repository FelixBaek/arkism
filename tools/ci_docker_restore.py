"""Run the backup and restore commands of the guides on the shipped Docker stack (.github/workflows/docker.yml).

The commands come out of docs/guides/docker.md, guide/backup-restore.md and guide/server.md (a new key for the
encrypted spaces) as they stand there, so one that stops working fails here and not at somebody's restore. The
stack of deploy/docker must be running. Its data is deleted on the way, so this runs only on a computer that
GitHub throws away afterwards.
"""
import base64
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import textwrap
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid

REPOSITORY = Path(__file__).resolve().parent.parent
DOCKER_GUIDE, BACKUP_GUIDE, SERVER_GUIDE = "docs/guides/docker.md", "guide/backup-restore.md", "guide/server.md"
API = "http://127.0.0.1:8091"
ROOT = ("sudo", "bash")
SPACE = {"workspace_id": "default", "project_id": "default", "user_id": "management:owner", "agent_id": ""}


def blocks(guide, heading):
    """The shell blocks of one section in order, up to the next heading of its level."""
    text = (REPOSITORY / guide).read_text(encoding="utf-8")
    section = text.split(f"\n{heading}\n", 1)[1]
    section = re.split(rf"(?m)^#{{1,{heading.index(' ')}}} ", section)[0]
    return [textwrap.dedent(block) for block in re.findall(r"(?ms)^ *```(?:bash|sh)\n(.*?)^ *```$", section)]


def inline(guide, command):
    """A command that the guide names in a sentence."""
    if f"`{command}`" not in (REPOSITORY / guide).read_text(encoding="utf-8"):
        sys.exit(f"{guide} no longer has {command!r}")
    return command


def run(script, folder=REPOSITORY, shell=("bash",), refused=False):
    print(textwrap.indent(script, "+ "), flush=True)
    code = subprocess.run([*shell, "-euo", "pipefail", "-c", script], cwd=folder, check=False).returncode
    if (code != 0) != refused:
        sys.exit(f"exit code {code}")


class Owner:
    """What the owner does on the API. The token of the first server must open every restored one."""

    def __init__(self):
        read = "docker compose -f deploy/docker/compose.yaml exec -T api cat secrets/owner.token"
        self.token = subprocess.check_output(read.split(), cwd=REPOSITORY, text=True).strip()

    def call(self, method, path, body=None, kind="application/json", wanted=range(200, 300)):
        body = json.dumps(body).encode() if isinstance(body, dict) else body
        headers = {"Authorization": "Bearer " + self.token, "Content-Type": kind, "Idempotency-Key": uuid.uuid4().hex}
        try:
            with urllib.request.urlopen(urllib.request.Request(API + path, body, headers, method=method), timeout=60) as answer:
                status, raw = answer.status, answer.read()
        except urllib.error.HTTPError as problem:
            status, raw = problem.code, problem.read()
        if status not in wanted:
            sys.exit(f"{method} {path}: {status} {raw!r}")
        return raw

    def post(self, path, body, kind="application/json"):
        return json.loads(self.call("POST", path, body, kind))

    def remember(self, text):
        """Save a memory with its source. Returns the memory's address and the source's id."""
        source = self.post("/v1/sources", {
            "scope": SPACE, "kind": "document", "text": text, "origin_product": "brain", "source_ref": "guide",
            "collected_at": "2026-01-01T00:00:00Z", "idempotency_key": uuid.uuid4().hex})
        span = {"content_hash": source["content_hash"], "start": 0, "end": len(text)}
        candidate = self.post("/v1/memory_candidates", {
            "scope": SPACE, "kind": "decision", "text": text,
            "sources": [{"source_id": source["id"], "locator": "original", "span": span}]})
        memory = self.post(f"/v1/memory_candidates/{candidate['id']}/review", {
            "scope": SPACE, "expected_revision": candidate["revision"], "action": "approve"})
        return address("memories", memory["id"]), source["id"]

    def attach(self, text):
        """Save a file, whose bytes are in the blobs volume and not in the database. Returns its address."""
        metadata = {"artifact": {"kind": "tool_output", "mime": "text/plain"}, "source": {
            "scope": SPACE, "kind": "document", "origin_product": "brain", "source_ref": "guide", "sensitivity": "public",
            "collected_at": "2026-01-01T00:00:00Z", "idempotency_key": uuid.uuid4().hex}}
        form = "".join(f"--part\r\nContent-Disposition: form-data; {name}\r\nContent-Type: {kind}\r\n\r\n{content}\r\n" for name, kind, content in (
            ('name="metadata"', "application/json", json.dumps(metadata)), ('name="file"; filename="a.txt"', "text/plain", text)))
        saved = self.post("/v1/sources/ingest", (form + "--part--\r\n").encode(), "multipart/form-data; boundary=part")
        return address("sources", f"{saved['source']['id']}/artifacts/{saved['artifact']['id']}")

    def delete(self, memory):
        revision = json.loads(self.call("GET", memory))["revision"]
        self.call("DELETE", memory.split("?")[0], {"scope": SPACE, "expected_revision": revision})

    def erase(self, source):
        """Erase a source for good. Returns the address of the deletion."""
        return address("privacy/deletions", self.post("/v1/privacy/deletions", {
            "scope": SPACE, "target_type": "source_event", "target_ids": [source], "reason": "owner_request",
            "idempotency_key": uuid.uuid4().hex})["id"])

    def wait(self, deletion, wanted):
        for _ in range(180):
            state = json.loads(self.call("GET", deletion))["privacy_deletion"]["state"]
            if state == wanted:
                return
            time.sleep(1)
        sys.exit(f"the deletion is {state}, not {wanted}")

    def reads(self, kept, gone=()):
        for path, text in kept.items():
            answer = self.call("GET", path)
            if text.encode() not in answer:
                sys.exit(f"{path}: {answer!r}, not {text!r}")
        for path in gone:
            self.call("GET", path, wanted=(404,))
        print(f"= the server holds the {len(kept)} records", flush=True)


def address(kind, record):
    return f"/v1/{kind}/{record}?" + urllib.parse.urlencode(SPACE)


def new_keys(owner, kept):  # last, because the archive key is not needed any more after it
    """Move the encrypted space from the key that the server made to one of the owner, and then to another."""
    settings = REPOSITORY / "deploy/docker/server.env"
    rest, old = settings.read_text(encoding="utf-8") if settings.exists() else "", ""
    restart = inline(SERVER_GUIDE, "docker compose -f deploy/docker/compose.yaml up -d")
    for _ in range(2):
        new = f"MEMORY_KEK={base64.b64encode(os.urandom(32)).decode()}\n"
        settings.write_text(rest + new + old.replace("KEK", "KEK_PREVIOUS", 1), encoding="utf-8")
        run(restart)
        run(inline(SERVER_GUIDE, "docker compose -f deploy/docker/compose.yaml run --rm --no-deps api memoryd --rewrap-keys"))
        settings.write_text(rest + new, encoding="utf-8")
        run(restart)
        owner.reads(kept)
        old = new


def copy_of_the_volumes(owner, kept):
    copy, restore = blocks(DOCKER_GUIDE, "## Back up and restore")
    run(copy)
    owner.reads(kept)
    run(restore, refused=True)  # the volumes hold data, which must stay
    owner.reads(kept)
    run(inline(DOCKER_GUIDE, "docker compose -f deploy/docker/compose.yaml down --volumes"))
    run(restore)
    owner.reads(kept)


def encrypted_archive(owner, kept, folder):
    once, backup, cleanup = blocks(BACKUP_GUIDE, "### Back up a server in Docker")
    run(blocks(BACKUP_GUIDE, "## Server")[0], folder)  # the key pair
    run(once, folder, ROOT)
    doomed, _ = owner.remember("The gate code is on the blue card.")
    _, source = owner.remember("The old address is on the red card.")
    deletion = owner.erase(source)
    owner.wait(deletion, "waiting_for_retention_or_backup")
    time.sleep(1)  # the name of an archive counts whole seconds
    run(backup + cleanup, folder, ROOT)
    owner.wait(deletion, "completed")  # no archive can hold the source any more
    owner.delete(doomed)  # the archive still has it
    run(f"cp /srv/arkism/backups/*.cms X.cms; chown {os.getuid()} X.cms secrets.tar", folder, ROOT)
    steps = [step.replace("$HOME/arkism", str(REPOSITORY)) for step in blocks(BACKUP_GUIDE, "### Restore into Docker")]
    run("[ $? = 0 ] || exit 1\n".join(steps), folder)  # bash -e goes on after a chain of commands that failed
    owner.reads(kept, gone=[doomed])
    run(inline(BACKUP_GUIDE, "docker compose -p arkism down --volumes"), REPOSITORY / "deploy/docker")
    owner.reads(kept)


def main():
    if os.environ.get("RUNNER_ENVIRONMENT") != "github-hosted":
        sys.exit("This deletes the Arkism stack of the computer it runs on. It runs only on a GitHub-hosted runner.")
    owner = Owner()
    # An encrypted space opens only with the archive key of the secrets volume, so all three volumes are needed.
    owner.call("PUT", "/v1/spaces/default/default/config", {"expected_revision": -1, "encryption": "on"})
    memory, file = "The deploy window is Tuesday morning.", "attached file bytes"
    kept = {owner.remember(memory)[0]: memory, owner.attach(file): file}
    copy_of_the_volumes(owner, kept)
    with tempfile.TemporaryDirectory() as folder:
        encrypted_archive(owner, kept, folder)
    owner.remember("A memory saved after the restore.")
    new_keys(owner, kept)


if __name__ == "__main__":
    main()
