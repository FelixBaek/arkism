"""The remote server update script (desktop/src-tauri/src/server_update.sh) against a fake host.

Everything runs in a temporary folder: fake sudo, id and systemctl come first on PATH, so the
script never touches a real service or a real install.
"""
import io
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "desktop/src-tauri/src/server_update.sh"
FILES = ["arkism", "arkism-crew", "memoryd", "memory-principal"]
SH = shutil.which(os.environ.get("ARKISM_TEST_SH", "sh")) or "sh"
SCHEMA_OLD = "database schema history incomplete; run --init-db with the migration owner"

FAKES = {
    # FAKE_SUDO=ok allows passwordless sudo; anything else fails like `sudo -n` without rights.
    # FAKE_KILL_AT=N kills the script instead of running its Nth sudo command.
    "sudo": r'''[ "${FAKE_SUDO:-}" = ok ] || exit 1
[ "$1" = -n ] && shift
if [ -n "${FAKE_KILL_AT:-}" ]; then
  n=$(($(cat "$FAKE_STATE/sudos" 2>/dev/null || echo 0) + 1)); echo $n > "$FAKE_STATE/sudos"
  [ $n -lt "$FAKE_KILL_AT" ] || { kill -9 "$(cat "$FAKE_STATE/script")"; exit 1; }
fi
exec "$@"
''',
    "id": 'echo "${FAKE_UID:-1000}"\n',
    "flock": '[ ! -e "$FAKE_STATE/locked" ]\n',
    "sleep": "exit 0\n",
    # A unit in FAKE_CRASHING has another process every time it is asked for.
    "systemctl": r'''case "$1" in
list-units) for u in ${FAKE_UNIT:-}; do [ -e "$FAKE_STATE/down" ] || echo "$u loaded active running Arkism"; done;;
show) case "$3 $5" in
  ExecStart*) echo "{ path=$FAKE_DIR/memoryd ; argv[]=$FAKE_DIR/memoryd --serve ; }";;
  "MainPID ${FAKE_CRASHING:-none}") if [ "$(cat "$FAKE_STATE/health")" = 0.1.5 ]; then echo 1000000001; else echo x >> "$FAKE_STATE/crashes"; wc -l < "$FAKE_STATE/crashes"; fi;;
  MainPID*) echo "${FAKE_PID:-1000000001}";;
  esac;;
restart) echo "$2" >> "$FAKE_STATE/restarts"; "$FAKE_DIR/memoryd" > "$FAKE_STATE/health";;
esac
''',
}

# The bundled arkism: `version` and a server-check reading what the restarted "memoryd" reported.
ARKISM = r'''case "$1" in
version) echo "{v}";;
server-check) h=$(cat "$FAKE_STATE/health"); [ "$h" != broken ] && {{ [ "$3" = "" ] || [ "$h" = "$3" ]; }};;
esac
'''
# The bundled memoryd: --check-indexes sees the schema only with the service's own database login.
MEMORYD = r'''if [ "${{1:-}}" = --check-indexes ]; then
  [ "$MEMORY_DATABASE_URL" = "$FAKE_DSN" ] && [ -n "{schema}" ] || exit 0
  echo '{{"level":"ERROR","msg":"memoryd stopped: {schema}"}}'; exit 1
fi
echo {health}
'''


def program(text):
    return "#!/bin/sh\n" + text


def bundle(version, health=None, extra=None, schema=""):
    out = io.BytesIO()
    with tarfile.open(fileobj=out, mode="w:gz") as tar:
        for name in FILES + ([extra] if extra else []):
            body = {"arkism": ARKISM.format(v=version), "memoryd": MEMORYD.format(health=health or version, schema=schema)}.get(
                name, f"echo {version}\n")
            data = program(body).encode()
            info = tarfile.TarInfo(name)
            info.size, info.mode = len(data), 0o755
            tar.addfile(info, io.BytesIO(data))
    return out.getvalue()


class ServerUpdateScript(unittest.TestCase):
    def setUp(self):
        self.root = Path(tempfile.mkdtemp())
        self.addCleanup(shutil.rmtree, self.root, True)
        self.bin, self.dir, self.state = (self.root / n for n in ("fakebin", "srv/bin", "state"))
        for d in (self.bin, self.dir, self.state):
            d.mkdir(parents=True)
        for name, text in FAKES.items():
            (self.bin / name).write_text(program(text), newline="\n")
            (self.bin / name).chmod(0o755)
        for name in FILES:
            (self.dir / name).write_text(program(ARKISM.format(v="0.1.5") if name == "arkism" else "echo 0.1.5\n"), newline="\n")
            (self.dir / name).chmod(0o755)
        (self.state / "health").write_text("0.1.5\n")
        # FAKE_DIR is the folder as the script spells it (pwd -P).
        where = subprocess.run([SH, "-c", 'cd "$1" && pwd -P', "sh", str(self.dir)], capture_output=True, text=True, check=True)
        self.env = {**{k: v for k, v in os.environ.items() if os.name == "nt"},
                    "PATH": os.pathsep.join([str(self.bin), os.path.dirname(SH), "/usr/bin", "/bin"]),
                    "FAKE_DIR": where.stdout.strip(), "FAKE_STATE": self.state.as_posix(), "FAKE_SUDO": "ok", "FAKE_UNIT": "arkism-api.service"}

    def command(self, version):
        # exec keeps the process id, which the fake sudo needs to kill the script.
        return [SH, "-c", 'echo $$ > "$FAKE_STATE/script"; exec "$0" "$@"', Path(SH).stem, str(SCRIPT), version, (self.dir / "arkism").as_posix()]

    def run_update(self, data, version="0.1.7", **env):
        return subprocess.run(self.command(version), input=data, capture_output=True, env={**self.env, **env}, timeout=120)

    def reset(self):
        """The host as setUp left it, for tests that try many cut-off points."""
        shutil.rmtree(self.root, True)
        self.setUp()

    def versions(self, folder):
        """The builds the files of a folder come from; one entry when it is not half replaced."""
        found = set()
        for name in FILES:
            text = (folder / name).read_text()
            found.add("0.1.5" if "0.1.5" in text else "0.1.7" if "0.1.7" in text or text.endswith("echo broken\n") else text)
        return found

    def installed(self):
        return {name: (self.dir / name).read_text() for name in FILES}

    def backups(self):
        return sorted(self.dir.glob(".backup-*"))

    def test_installs_backs_up_restarts_and_checks(self):
        r = self.run_update(bundle("0.1.7"))
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertIn(b"ok 0.1.7", r.stdout)
        self.assertIn("echo 0.1.7", self.installed()["memoryd"])
        (backup,) = self.backups()
        self.assertIn("echo 0.1.5", (backup / "memoryd").read_text())
        self.assertEqual((self.state / "restarts").read_text(), "arkism-api.service\n")
        self.assertEqual(list(self.dir.glob(".update-*")), [])

    def test_a_new_server_that_does_not_come_up_is_rolled_back(self):
        before = self.installed()
        r = self.run_update(bundle("0.1.7", health="broken"))
        self.assertEqual(r.returncode, 3)
        self.assertIn(b"health_failed_rolled_back", r.stderr)
        self.assertEqual(self.installed(), before)
        self.assertEqual((self.state / "restarts").read_text().count("\n"), 2)

    @unittest.skipIf(os.name == "nt" or os.geteuid() == 0, "root writes a read-only folder anyway; Windows has no such mode")
    def test_without_write_or_sudo_nothing_changes(self):
        before = self.installed()
        self.dir.chmod(0o555)
        self.addCleanup(self.dir.chmod, 0o755)
        r = self.run_update(bundle("0.1.7"), FAKE_SUDO="no")
        self.assertEqual(r.returncode, 3)
        self.assertTrue(r.stderr.startswith(b"needs_write"), r.stderr)
        self.assertEqual(self.installed(), before)

    def test_a_writable_folder_still_needs_sudo_to_restart(self):
        r = self.run_update(bundle("0.1.7"), FAKE_SUDO="no")
        self.assertIn(b"needs_sudo_restart: arkism-api.service", r.stderr)
        self.assertEqual(self.backups(), [])

    def test_root_needs_no_sudo(self):
        r = self.run_update(bundle("0.1.7"), FAKE_SUDO="no", FAKE_UID="0")
        self.assertEqual(r.returncode, 0, r.stderr)

    def test_no_service_stops_before_changing_anything(self):
        r = self.run_update(bundle("0.1.7"), FAKE_UNIT="")
        self.assertTrue(r.stderr.startswith(b"no_service"), r.stderr)
        self.assertEqual(self.backups(), [])

    def test_unexpected_bundle_contents_are_refused(self):
        before = self.installed()
        for data, version in ((bundle("0.1.7", extra="evil"), "0.1.7"), (bundle("0.1.6"), "0.1.7")):
            r = self.run_update(data, version)
            self.assertTrue(r.stderr.startswith(b"bad_archive"), r.stderr)
        self.assertEqual(self.installed(), before)
        self.assertEqual(self.backups(), [])
        self.assertEqual(list(self.dir.glob(".update-*")), [])

    def test_every_service_must_keep_running_not_only_the_api(self):
        units = {"FAKE_UNIT": "arkism-api.service arkism-worker.service"}
        r = self.run_update(bundle("0.1.7"), FAKE_CRASHING="arkism-worker.service", **units)
        self.assertIn(b"health_failed_rolled_back", r.stderr)
        self.assertEqual(self.versions(self.dir), {"0.1.5"})
        r = self.run_update(bundle("0.1.7"), **units)
        self.assertEqual(r.returncode, 0, r.stderr)

    def service(self, dsn):
        """A process with a service's environment, as systemd would have started it."""
        pid = self.state / "service.pid"
        p = subprocess.Popen([SH, "-c", 'echo $$ > "$1"; read -r _', "sh", pid.as_posix()], stdin=subprocess.PIPE,
                             env={**os.environ, "MEMORY_DATABASE_URL": dsn, "MEMORY_ODD": "a b='c' $(x)"})
        self.addCleanup(p.wait)
        self.addCleanup(p.stdin.close)
        while not (pid.exists() and pid.read_text().strip()):
            pass
        return pid.read_text().strip()

    def test_a_needed_migration_stops_before_any_change_and_leaves_the_new_program(self):
        dsn = "postgres://arkism_app:p w'\"$@127.0.0.1/arkism"
        pid, before = self.service(dsn), self.installed()
        r = self.run_update(bundle("0.1.7", schema=SCHEMA_OLD), FAKE_PID=pid, FAKE_DSN=dsn)
        self.assertEqual(r.returncode, 3)
        new = self.dir / ".next-0.1.7"
        self.assertEqual(r.stderr.decode().strip(), f"needs_migration {self.env['FAKE_DIR']}/.next-0.1.7/memoryd")
        self.assertEqual(self.versions(new), {"0.1.7"})
        self.assertNotIn(b"p w", r.stdout + r.stderr)
        self.assertEqual((self.installed(), self.backups(), (self.state / "restarts").exists()), (before, [], False))
        # After the migration the same update goes through.
        r = self.run_update(bundle("0.1.7"), FAKE_PID=pid, FAKE_DSN=dsn)
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertFalse(new.exists())

    def test_a_build_older_than_the_database_is_refused_before_any_change(self):
        pid, before = self.service("dsn"), self.installed()
        r = self.run_update(bundle("0.1.7", schema="database schema history incompatible"), FAKE_PID=pid, FAKE_DSN="dsn")
        self.assertEqual(r.stderr.strip(), b"schema_incompatible")
        self.assertEqual((self.installed(), self.backups()), (before, []))

    def test_a_second_update_waits_for_the_first(self):
        (self.state / "locked").touch()
        r = self.run_update(bundle("0.1.7"))
        self.assertEqual(r.stderr.strip(), b"update_running")
        self.assertEqual(self.backups(), [])

    def test_a_lost_connection_does_not_stop_the_update(self):
        for step in (b"found", b"services", b"backup", b"replace", b"restart"):
            for health, left in ((None, "0.1.7"), ("broken", "0.1.5")):
                with self.subTest(step=step, health=health):
                    self.reset()
                    p = subprocess.Popen(self.command("0.1.7"), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE, env=self.env)
                    p.stderr.close()
                    p.stdin.write(bundle("0.1.7", health=health))
                    p.stdin.close()
                    line = b""
                    while not line.startswith(b"step " + step):
                        line = p.stdout.readline()
                        self.assertTrue(line, "the script ended before this step")
                    p.stdout.close()
                    self.assertEqual(p.wait(120), 3 if health else 0)
                    self.assertEqual(self.versions(self.dir), {left})
                    self.assertEqual((self.state / "health").read_text().strip(), left)
                    self.assertFalse((self.dir / ".update-pending").exists())

    def test_a_connection_lost_while_sending_changes_nothing(self):
        before = self.installed()
        data = bundle("0.1.7")
        r = self.run_update(data[: len(data) // 2])
        self.assertTrue(r.stderr.startswith(b"bad_archive"), r.stderr)
        self.assertEqual((self.installed(), self.backups()), (before, []))

    def test_a_killed_update_never_loses_the_last_good_build(self):
        """Kill the script at each privileged command, take the services down, then retry with a build that
        cannot start: the rollback must return to the old build, and no backup may mix two builds."""
        at = done = 0
        while not done:
            at += 1
            with self.subTest(kill_at=at):
                self.reset()
                killed = self.run_update(bundle("0.1.7"), FAKE_KILL_AT=str(at))
                done = killed.returncode == 0
                if at == 1 or done:  # the check for sudo itself, and the run that was not killed
                    continue
                settled = (self.state / "health").read_text().strip() == "0.1.7"
                pending = (self.dir / ".update-pending").exists()
                if pending:
                    (self.state / "down").touch()
                r = self.run_update(bundle("0.1.7", health="broken"))
                self.assertIn(b"health_failed_rolled_back", r.stderr)
                for folder in [self.dir, *self.backups()]:
                    self.assertEqual(len(self.versions(folder)), 1, folder)
                self.assertNotIn("broken", self.installed()["memoryd"])
                if not settled:
                    self.assertEqual(self.versions(self.dir), {"0.1.5"})
                self.assertFalse((self.dir / ".update-pending").exists())
                self.assertEqual(list(self.dir.glob(".update-*")) + list(self.dir.glob("*.part")), [])
        self.assertGreater(at, 15)

    def test_a_failed_rollback_keeps_the_good_backup_for_the_next_run(self):
        # The old build cannot start either (its schema is gone), so both checks fail.
        good = self.installed()
        (self.dir / "memoryd").write_text(program("echo broken\n"), newline="\n")
        r = self.run_update(bundle("0.1.7", health="broken"))
        self.assertTrue(r.stderr.startswith(b"rollback_failed "), r.stderr)
        self.assertTrue((self.dir / ".update-pending").exists())
        (self.state / "down").touch()
        r = self.run_update(bundle("0.1.8"), "0.1.8")
        self.assertEqual(r.returncode, 0, r.stderr)
        self.assertEqual(len(self.backups()), 1)
        self.assertEqual((self.backups()[0] / "arkism").read_text(), good["arkism"])

    def test_only_the_newest_backups_are_kept(self):
        for day in range(1, 6):
            (self.dir / f".backup-2026010{day}-000000").mkdir()
        (self.dir / ".backup-mine").mkdir()
        self.assertEqual(self.run_update(bundle("0.1.7")).returncode, 0)
        names = [b.name for b in self.backups()]
        self.assertEqual(names[:2] + names[3:], [".backup-20260104-000000", ".backup-20260105-000000", ".backup-mine"])
        self.assertEqual(len(names), 4)


if __name__ == "__main__":
    unittest.main()
