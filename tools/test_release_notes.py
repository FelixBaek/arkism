import contextlib
import io
import os
import re
import subprocess
import tempfile
import unittest
from pathlib import Path

import release_notes as r

UI = "Popup drags\n\nWhy: x\nVerified: y\n\n제목: 팝업 끌기\n이유: x\n검증: y\n"
STUDY = UI.replace("Popup drags", "Memory map stays still") + "Task: PSY-02\nResearch: changes what the map shows\n"
NOT_STUDY = UI + "Task: PSY-02\nResearch: none\n"


class ReleaseNotesTest(unittest.TestCase):
    def test_groups_and_both_languages(self):
        text = r.notes([
            ("a" * 40, UI, ["desktop/ui/popup-drag.js", "desktop/ui/app.css"]),
            ("b" * 40, STUDY, ["desktop/ui/memory-bubbles.js"]),
            ("c" * 40, "Old style subject\n\nbody", ["internal/crewrun/nodes.go", "desktop/ui/x.js", "internal/a.go"]),
            ("d" * 40, NOT_STUDY, [".github/workflows/release.yml"]),
        ], "Arkism 0.1.3")
        self.assertEqual(text.splitlines()[0], "# Arkism 0.1.3")
        research, app, engine, build = (text.index(h) for h in (
            "## 연구 변경 · Research changes", "## 앱 화면 · App", "## 엔진·서버 · Engine & server",
            "## 빌드·배포·도구 · Build, release & tools"))
        self.assertTrue(research < app < engine < build)
        self.assertIn("- **팝업 끌기** · Memory map stays still (PSY-02) `bbbbbbb`", text)
        self.assertIn("- **팝업 끌기** · Popup drags `aaaaaaa`", text)
        self.assertIn("- Old style subject `ccccccc`", text)
        self.assertNotIn("## 문서", text)

    def test_empty_range(self):
        self.assertIn("바뀐 점 없음 · No changes", r.notes([], "Arkism"))

    def test_one_ref_covers_its_whole_history(self):
        # the first tag has no previous one: a bare ref must still include the commit it points at; notes skip merge commits
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            r.main(["--range", "HEAD"])
        subject = subprocess.run(["git", "log", "-1", "--no-merges", "--format=%s"], capture_output=True, text=True, check=True).stdout.strip()
        self.assertIn(subject, out.getvalue())

    def test_the_previous_release_is_never_an_sdk_tag(self):
        # sdk-v* tags are in the same history; the notes of an app release start at the app release before it
        env = {**os.environ, "GIT_CONFIG_GLOBAL": os.devnull, "GIT_CONFIG_NOSYSTEM": "1", "GITHUB_REF_NAME": "v0.1.40"}
        for who in ("AUTHOR", "COMMITTER"):
            env.update({f"GIT_{who}_NAME": "t", f"GIT_{who}_EMAIL": "t@example.com"})
        with tempfile.TemporaryDirectory() as repo:
            env["DIR"] = repo
            for tag in ("v0.1.39", "sdk-v0.2.1", "v0.1.40"):
                subprocess.run(["bash", "-c", 'git init -q; git commit -q --allow-empty -m "$0"; git tag "$0"', tag],
                               cwd=repo, env=env, check=True)
            for path in ("desktop/build-windows.sh",):  # release.yml joins once its own change is merged
                text = (Path(r.__file__).resolve().parents[1] / path).read_text(encoding="utf-8")
                command = re.search(r'prev="\$\((git .*?)\)"', text).group(1)
                found = subprocess.run(["bash", "-c", command], cwd=repo, env=env, check=True, capture_output=True, text=True)
                self.assertEqual(found.stdout.strip(), "v0.1.39", path)


if __name__ == "__main__":
    unittest.main()
