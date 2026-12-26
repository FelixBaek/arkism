"""deploy/docker/entrypoint.sh, the embed service of compose.yaml and tools/audit_retention.sh against fake programs: no Docker, no database.

Fake memoryd, memory-principal, psql and pg_isready come first on PATH; the fake memory-principal
keeps each principal's current token in a file, with the same refusals as the real one. How a token is
replaced in one safe step is tested with the program itself (cmd/memory-principal).
"""
import os
import re
import shutil
import signal
import subprocess
import tempfile
import textwrap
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
    # db/<id>.token, .days, .active; grants is one line per grant.
    "memory-principal": r'''id= mode=grant project= file= within=720 reset=
while [ $# -gt 0 ]; do case "$1" in
--generate-token-file) [ ! -e "$2" ] || exit 1; { od -An -tx1 -N21 /dev/urandom | tr -d ' \n'; echo x; } > "$2"; exit;;
--principal) id=$(echo "$2" | tr : _); shift;;
--project) project=$2; shift;;
--token-status) mode=status;;
--renew-token-file) mode=renew file=$2; shift;;
--renew-within) within=${2%h}; shift;;
--reset-token) reset=1;;
esac; shift; done
db="$FAKE/db/$id"; now=$(cat "$db.token" 2>/dev/null)
case $MEMORY_DATABASE_URL in *//arkism_init:*) ;; *) exit 1;; esac
case $mode in
status) [ "$now" = "$MEMORY_PRINCIPAL_TOKEN" ] || exit 1
  echo "{\"principal_id\":\"$id\",\"active\":$(cat "$db.active"),\"days_left\":$(cat "$db.days")}";;
renew) if [ -z "$reset" ]; then
    [ "$now" = "$(cat "$file")" ] || exit 1
    [ "$(cat "$db.active")" = true ] && [ $(($(cat "$db.days") * 24)) -le "$within" ] || exit 0
  fi
  od -An -tx1 -N21 /dev/urandom | tr -d ' \n' > "$file"; echo x >> "$file"
  cp "$file" "$db.token"; echo 90 > "$db.days"; echo true > "$db.active"
  echo "this principal has a new token: $id" >&2;;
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
        # Into files: the look at the token in the background ends when this program is gone, and with pipes it stays until they close.
        with tempfile.TemporaryFile("w+") as out, tempfile.TemporaryFile("w+") as err:
            r = subprocess.run([SH, str(SCRIPT), *args], stdout=out, stderr=err, env={**self.env, **env}, timeout=60)
            out.seek(0), err.seek(0)
            r = subprocess.CompletedProcess(r.args, r.returncode, out.read(), err.read())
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

    def test_the_own_token_is_replaced_early_and_those_of_others_on_their_last_day(self):
        self.setup_stack()
        for left, replaced in ((31, ()), (30, ("worker",)), (2, ("worker",)), (1, ("owner", "worker", "agent")), (-1, ("owner", "worker", "agent"))):
            before = {n: self.token(n) for n in ("owner", "worker", "agent")}
            for principal in ("management_owner", "worker", "agent"):
                self.days(principal, left)
            r = self.setup_stack()
            for name, principal in (("owner", "management_owner"), ("worker", "worker"), ("agent", "agent")):
                self.assertEqual(self.token(name) != before[name], name in replaced, f"{name} with {left} days left")
                self.assertEqual(self.token(name), self.database_token(principal))
            self.assertEqual(r.stderr.count("has a new token"), len(replaced))

    def test_setup_is_quiet_while_the_tokens_are_young(self):
        self.setup_stack()
        before = self.token("worker")
        r = self.setup_stack()
        self.assertEqual((r.stderr, self.token("worker")), ("", before))

    def test_rotate_replaces_the_named_token(self):
        self.setup_stack()
        for args, name, principal in ((["rotate"], "owner", "management_owner"), (["rotate", "agent"], "agent", "agent")):
            before = self.token(name)
            r = self.run_role(*args)
            self.assertEqual(r.returncode, 0, r.stderr)
            self.assertNotEqual(self.token(name), before)
            self.assertEqual(self.token(name), self.database_token(principal))
            self.assertIn(f"the {name} token was replaced", r.stdout)
        self.assertEqual(self.run_role("rotate", "../x").returncode, 2)

    @unittest.skipIf(os.name == "nt", "Windows cannot send SIGTERM to a shell")
    def test_the_worker_ends_when_its_token_is_replaced_and_compose_starts_it_with_the_new_one(self):
        self.setup_stack()
        p = self.start("worker")
        self.wait_for(lambda: self.starts("-worker"), "memoryd did not start")
        self.run_role("rotate", "worker")
        self.assertNotEqual(p.wait(20), 0)
        self.assertIn(b"the worker token is new", p.stdout.read())
        self.start("worker")
        self.wait_for(lambda: len(self.starts("-worker")) == 2, "memoryd did not start again")
        self.assertIn(self.token("worker"), self.starts("-worker")[1])

    @unittest.skipIf(os.name == "nt", "Windows cannot send SIGTERM to a shell")
    def test_a_server_that_never_starts_again_still_looks_at_its_tokens_every_day(self):
        self.setup_stack()
        for role, flag, replaced in (("worker", "-worker", False), ("api", "-listen", True)):
            self.days("worker", 90)
            (self.fake / "day").write_text("1")
            (self.root / "bin/date").write_text('#!/bin/sh\ncat "$FAKE/day"\n', newline="\n")
            (self.root / "bin/date").chmod(0o755)
            before = self.token("worker")
            p = self.start(role)
            self.wait_for(lambda: self.starts(flag), "memoryd did not start")
            self.days("worker", 5)
            time.sleep(1)
            self.assertEqual(self.token("worker"), before)
            (self.fake / "day").write_text("2")
            if replaced:
                self.assertNotEqual(p.wait(20), 0)
            else:
                time.sleep(1)
                p.send_signal(signal.SIGTERM)
                p.wait(20)
            self.assertEqual(self.token("worker") != before, replaced)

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

    @unittest.skipIf(os.name == "nt", "Windows cannot send SIGTERM to a shell")
    def test_the_retention_service_deletes_once_a_day_and_goes_on_after_a_failure(self):
        self.setup_stack()
        days = '#!/bin/sh\n[ "$1" = 86400 ] || exec /bin/sleep "$1"\necho day >> "$FAKE/days"; [ $(wc -l < "$FAKE/days") -lt 3 ] || exec /bin/sleep 60 > /dev/null 2>&1\n'
        (self.root / "bin/sleep").write_text(days, newline="\n")
        (self.root / "bin/sleep").chmod(0o755)
        memoryd = self.root / "bin/memoryd"
        memoryd.write_text(memoryd.read_text() + '[ "$2" != execute ] || [ "$(wc -l < "$FAKE/memoryd")" -ne 2 ] || exit 1\n', newline="\n")
        p = subprocess.Popen([SH, str(SCRIPT), "retention", "daily"], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, env=self.env)
        self.addCleanup(p.stdout.close)
        self.addCleanup(p.wait)
        self.addCleanup(p.kill)
        self.wait_for(lambda: len(self.starts("-audit-expiry execute")) == 3, "it did not go on")
        p.send_signal(signal.SIGTERM)
        self.assertEqual(p.wait(20), 0)
        self.assertIn(b"retention did not finish", p.stdout.read())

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

    @unittest.skipIf(os.name == "nt", "Windows has no process groups")
    def test_the_embed_service_downloads_no_model_when_search_by_meaning_is_off(self):
        compose = (ROOT / "deploy/docker/compose.yaml").read_text(encoding="utf-8")
        embed = compose[compose.index("  embed:\n"):compose.index("  setup:\n")].replace("$$", "$")
        start = textwrap.dedent(re.search(r"      - \|\n((?: {8}.*\n)+)", embed)[1])
        check = re.search(r'test: \["CMD-SHELL", "(.*)"\]', embed)[1]
        ollama = self.root / "bin/ollama"
        # The real one has the model after a pull.
        ollama.write_text('#!/bin/sh\necho "$1" >> "$FAKE/ollama"\ncase "$1" in serve) exec sleep 60;; pull) touch "$FAKE/model";; show) [ -e "$FAKE/model" ];; esac\n', newline="\n")
        ollama.chmod(0o755)
        for embedder, called in (("none", {"serve", "list"}), ("ollama", {"serve", "list", "show", "pull"})):
            (self.fake / "ollama").unlink(missing_ok=True)
            env = {**self.env, "ARKISM_EMBEDDER": embedder}
            self.assertEqual(subprocess.run([SH, "-c", check], env=env, timeout=60).returncode == 0, embedder == "none")
            p = subprocess.Popen([SH, "-c", start], env=env, start_new_session=True)
            try:
                self.wait_for(lambda: called <= set((self.fake / "ollama").read_text().split()) if (self.fake / "ollama").exists() else False, "the service did not get ready")
                time.sleep(0.5)
                self.assertEqual(set((self.fake / "ollama").read_text().split()), called)
                self.assertIsNone(p.poll(), "the container whose network the others use ended")
                self.assertEqual(subprocess.run([SH, "-c", check], env=env, timeout=60).returncode, 0)
            finally:
                os.killpg(p.pid, signal.SIGKILL)
                p.wait()


if __name__ == "__main__":
    unittest.main()
