"""deploy/docker/entrypoint.sh, the embed service of compose.yaml and tools/audit_retention.sh against fake programs: no Docker, no database.

Fake memoryd, memory-principal, psql and pg_isready come first on PATH; the fake memory-principal
keeps each principal's current token in a file, with the same refusals as the real one.
"""
import json
import os
import re
import shutil
import signal
import subprocess
import tempfile
import time
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
SCRIPT = ROOT / "deploy/docker/entrypoint.sh"
SH = shutil.which(os.environ.get("ARKISM_TEST_SH", "sh")) or "sh"

FAKES = {
    "pg_isready": "exit 0\n",
    "psql": 'case "$*" in *pg_database*) echo 1;; esac\n',
    "memoryd": r'''echo "$* token=${MEMORY_WORKER_TOKEN:-} url=${MEMORY_DATABASE_URL%%:*}//$(echo "${MEMORY_DATABASE_URL:-}" | sed 's,.*//\([^:]*\):.*,\1,')" >> "$FAKE/memoryd"
case "$1" in
-reindex) [ "${MEMORY_EMBEDDER:-none}" != none ] || exit 1;; # nothing to queue for: the real one refuses
-listen|-worker) [ ! -e "$FAKE/exit" ] || exit "$(cat "$FAKE/exit")"; while [ -d "$FAKE" ] && [ ! -e "$FAKE/stop" ]; do sleep 0.1; done;;
esac
''',
    # db/<id>.token, .previous, .days, .active; grants is one line per grant.
    "memory-principal": r'''id= mode=grant project=
while [ $# -gt 0 ]; do case "$1" in
--generate-token-file) [ ! -e "$2" ] || exit 1; { od -An -tx1 -N21 /dev/urandom | tr -d ' \n'; echo x; } > "$2"; exit;;
--principal) id=$(echo "$2" | tr : _); shift;;
--project) project=$2; shift;;
--token-status) mode=status;;
--rotate-token) mode=rotate;;
esac; shift; done
db="$FAKE/db/$id"; now=$(cat "$db.token" 2>/dev/null)
case $MEMORY_DATABASE_URL in *//arkism_init:*) ;; *) exit 1;; esac
case $mode in
status) [ "$now" = "$MEMORY_PRINCIPAL_TOKEN" ] || exit 1
  d=$(cat "$db.days"); due=false; [ "$d" -gt 30 ] || due=true
  echo "{\"principal_id\":\"$id\",\"active\":$(cat "$db.active"),\"needs_rotation\":$due,\"days_left\":$d}";;
rotate) [ "$now" = "$MEMORY_PRINCIPAL_TOKEN" ] && [ "$(cat "$db.previous")" = "$MEMORY_PREVIOUS_PRINCIPAL_TOKEN" ] && exit
  [ "$now" = "$MEMORY_PREVIOUS_PRINCIPAL_TOKEN" ] && [ "$(cat "$db.active")" = true ] || exit 1
  echo "$now" > "$db.previous"; echo "$MEMORY_PRINCIPAL_TOKEN" > "$db.token"; echo 90 > "$db.days"
  [ ! -e "$FAKE/cut" ] || { rm "$FAKE/cut"; exit 1; };;
grant) [ -z "$now" ] || [ "$now" = "$MEMORY_PRINCIPAL_TOKEN" ] || exit 1
  [ -n "$now" ] || echo 90 > "$db.days"
  echo "$MEMORY_PRINCIPAL_TOKEN" > "$db.token"; echo true > "$db.active"; echo "$id $project" >> "$FAKE/grants";;
esac
''',
}


class DockerEntrypoint(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root, True)
        self.fake, self.secrets, bin_ = self.root / "fake", self.root / "secrets", self.root / "bin"
        for d in (self.fake / "db", self.secrets, bin_):
            d.mkdir(parents=True)
        for name, text in FAKES.items():
            (bin_ / name).write_text("#!/bin/sh\n" + text, newline="\n")
            (bin_ / name).chmod(0o755)
        self.env = {**os.environ, "PATH": os.pathsep.join([str(bin_), os.path.dirname(SH), "/usr/bin", "/bin"]),
                    "FAKE": self.fake.as_posix(), "ARKISM_SECRETS": self.secrets.as_posix(),
                    "POSTGRES_PASSWORD": "x", "ARKISM_TOKEN_WATCH_SECONDS": "0.2"}

    def run_role(self, *args, **env):
        r = subprocess.run([SH, str(SCRIPT), *args], capture_output=True, text=True, env={**self.env, **env}, timeout=60)
        for token in self.secrets.glob("*.token*"):
            self.assertNotIn(token.read_text().strip(), r.stdout + r.stderr, "a token was printed")
        return r

    def setup_stack(self, **env):
        r = self.run_role("setup", **env)
        self.assertEqual(r.returncode, 0, r.stderr)
        return r

    def start(self, role):
        p = subprocess.Popen([SH, str(SCRIPT), role], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env=self.env)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.wait)
        self.addCleanup((self.fake / "stop").touch)
        return p

    def days(self, principal, days):
        (self.fake / f"db/{principal}.days").write_text(f"{days}\n")

    def token(self, name):
        return (self.secrets / f"{name}.token").read_text().strip()

    def database_token(self, principal):
        return (self.fake / f"db/{principal}.token").read_text().strip()

    def starts(self, flag):
        try:
            return [line for line in (self.fake / "memoryd").read_text().splitlines() if line.startswith(flag)]
        except FileNotFoundError:
            return []

    def wait_for(self, what, message):
        until = time.time() + 20
        while not what():
            self.assertLess(time.time(), until, message)
            time.sleep(0.1)

    def test_setup_renews_a_due_or_expired_worker_token_and_only_warns_about_the_others(self):
        self.setup_stack()
        for left in (30, -1):
            before = {n: self.token(n) for n in ("owner", "worker", "agent")}
            for principal in ("management_owner", "worker", "agent"):
                self.days(principal, left)
            r = self.setup_stack()
            self.assertNotEqual(self.token("worker"), before["worker"])
            self.assertEqual(self.token("worker"), self.database_token("worker"))
            self.assertEqual((self.token("owner"), self.token("agent")), (before["owner"], before["agent"]))
            self.assertIn(f"the owner token expires; days left: {left}.", r.stderr)
            self.assertIn("arkism-entrypoint rotate agent", r.stderr)

    def test_setup_is_quiet_while_the_tokens_are_young(self):
        self.setup_stack()
        before = self.token("worker")
        r = self.setup_stack()
        self.assertEqual((r.stderr, self.token("worker")), ("", before))

    def test_a_rotation_cut_off_after_the_database_change_is_finished_by_the_next_start(self):
        self.setup_stack()
        self.days("worker", 5)
        (self.fake / "cut").touch()
        r = self.setup_stack()
        self.assertIn("could not be renewed", r.stderr)
        self.assertNotEqual(self.token("worker"), self.database_token("worker"))
        self.setup_stack()
        self.assertEqual(self.token("worker"), self.database_token("worker"))
        self.assertEqual(list(self.secrets.glob("*.next")), [])

    def test_a_half_written_next_token_is_replaced(self):
        self.setup_stack()
        before = self.token("worker")
        (self.secrets / "worker.token.next").write_text("short")
        self.setup_stack()
        self.assertNotEqual(self.token("worker"), before)
        self.assertEqual(self.token("worker"), self.database_token("worker"))

    def test_rotate_replaces_the_named_token(self):
        self.setup_stack()
        for args, name, principal in ((["rotate"], "owner", "management_owner"), (["rotate", "agent"], "agent", "agent")):
            before = self.token(name)
            r = self.run_role(*args)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertNotEqual(self.token(name), before)
            self.assertEqual(self.token(name), self.database_token(principal))
        self.assertEqual(self.run_role("rotate", "../x").returncode, 2)

    def test_the_worker_starts_again_when_its_token_is_replaced(self):
        self.setup_stack()
        self.start("worker")
        self.wait_for(lambda: self.starts("-worker"), "memoryd did not start")
        self.run_role("rotate", "worker")
        self.wait_for(lambda: len(self.starts("-worker")) == 2, "memoryd did not start again")
        self.assertIn(self.token("worker"), self.starts("-worker")[1])

    def test_the_api_renews_before_it_starts(self):
        self.setup_stack()
        self.days("worker", -3)
        before = self.token("worker")
        self.start("api")
        self.wait_for(lambda: self.starts("-listen"), "memoryd did not start")
        self.assertNotEqual(self.token("worker"), before)
        self.assertIn(self.token("worker"), self.starts("-listen")[0])
        self.assertEqual(self.token("worker"), self.database_token("worker"))
        self.assertIn("//arkism_app", self.starts("-listen")[0])

    def test_turning_the_embedder_off_starts_and_on_again_queues_every_record(self):
        self.setup_stack()
        (self.fake / "exit").write_text("0")
        queued = []
        for embedder in ("ollama", "ollama", "none", "none", "ollama"):
            r = self.run_role("api", MEMORY_EMBEDDER=embedder, OLLAMA_MODEL="m")
            self.assertEqual(r.returncode, 0, r.stderr)
            queued.append(len(self.starts("-reindex")))
        self.assertEqual(queued, [1, 1, 1, 1, 2])
        self.assertEqual(len(self.starts("-listen")), 5)

    def test_memoryd_exit_code_ends_the_role(self):
        self.setup_stack()
        (self.fake / "exit").write_text("7")
        self.assertEqual(self.run_role("worker").returncode, 7)

    @unittest.skipIf(os.name == "nt", "Windows cannot send SIGTERM to a shell")
    def test_a_stop_reaches_memoryd(self):
        self.setup_stack()
        p = self.start("worker")
        self.wait_for(lambda: self.starts("-worker"), "memoryd did not start")
        p.send_signal(signal.SIGTERM)
        p.wait(20)
        self.assertEqual(len(self.starts("-worker")), 1)

    def test_another_project_adds_its_grants_but_never_reactivates_a_revoked_principal(self):
        self.setup_stack()
        (self.fake / "db/agent.active").write_text("false\n")
        r = self.setup_stack(ARKISM_PROJECT="work")
        grants = (self.fake / "grants").read_text()
        self.assertIn("management_owner work", grants)
        self.assertIn("worker work", grants)
        self.assertNotIn("agent work", grants)
        self.assertIn("agent is revoked", r.stderr)

    def test_an_install_from_before_the_marker_named_its_space_keeps_its_grants(self):
        self.setup_stack()
        for marker in self.secrets.glob("*.registered"):
            marker.write_text("")
        before = (self.fake / "grants").read_text()
        self.setup_stack()
        self.assertEqual((self.fake / "grants").read_text(), before)

    def test_retention_runs_as_the_schema_owner_and_only_previews_by_default(self):
        self.setup_stack()
        for args, mode in ((["retention"], "preview"), (["retention", "execute"], "execute")):
            self.assertEqual(self.run_role(*args).returncode, 0)
            self.assertIn(f"-audit-expiry {mode} token= url=postgres//arkism_init", (self.fake / "memoryd").read_text())

    def test_the_retention_script_works_with_this_image_and_passes_every_setting(self):
        config, bin_ = self.root / "srv/config", self.root / "bin"
        config.mkdir(parents=True)
        (config / "init.url").write_text("postgres://arkism_init:x@db/arkism\n", newline="\n")
        (config / "image").write_text("arkism-server\n", newline="\n")
        # `docker run --rm --network host --env-file FILE IMAGE ARGS...` runs the image's entrypoint.
        (bin_ / "docker").write_text('#!/bin/sh\ncp "$6" "$FAKE/env"; shift 7; exec "$FAKE_SH" "$ENTRY" "$@"\n', newline="\n")
        (bin_ / "docker").chmod(0o755)
        env = {**self.env, "ARKISM_ROOT": (self.root / "srv").as_posix(), "FAKE_SH": Path(SH).stem, "ENTRY": SCRIPT.as_posix(),
               "ARKISM_LLM_TRACE_RETENTION_DAYS": "0", "ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS": "7"}
        r = subprocess.run([SH, str(ROOT / "tools/audit_retention.sh"), "execute"], capture_output=True, text=True, env=env, timeout=60)
        self.assertEqual(r.returncode, 0, r.stderr)
        passed = (self.fake / "env").read_text().splitlines()
        self.assertIn("ARKISM_LLM_TRACE_RETENTION_DAYS=0", passed)
        self.assertIn("ARKISM_RETRIEVAL_TRACE_RETENTION_DAYS=7", passed)
        self.assertIn("MEMORY_AUDIT_RETENTION_DAYS=30", passed)
        self.assertIn("-audit-expiry execute", (self.fake / "memoryd").read_text())
        self.assertEqual(list(config.glob(".audit-env.*")), [])

    def test_the_embed_service_downloads_no_model_when_search_by_meaning_is_off(self):
        compose = (ROOT / "deploy/docker/compose.yaml").read_text(encoding="utf-8")
        embed = compose[compose.index("  embed:\n"):compose.index("  setup:\n")].replace("$$", "$")
        start = json.loads(re.search(r"entrypoint: (\[.*\])", embed)[1])[2]
        check = json.loads(re.search(r"test: (\[.*\])", embed)[1])[1]
        ollama = self.root / "bin/ollama"
        ollama.write_text('#!/bin/sh\necho "$1" >> "$FAKE/ollama"\n[ "$1" != show ]\n', newline="\n")
        ollama.chmod(0o755)
        for embedder, called, healthy in (("none", {"serve"}, True), ("ollama", {"serve", "list", "pull"}, False)):
            (self.fake / "ollama").unlink(missing_ok=True)
            env = {**self.env, "ARKISM_EMBEDDER": embedder}
            subprocess.run([SH, "-c", start], env=env, timeout=60)
            self.assertEqual(set((self.fake / "ollama").read_text().split()), called)
            self.assertEqual(subprocess.run([SH, "-c", check], env=env, timeout=60).returncode == 0, healthy)


if __name__ == "__main__":
    unittest.main()
