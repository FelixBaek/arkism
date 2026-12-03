"""Native Windows file-boundary checks for the measurement harness."""
from concurrent.futures import ThreadPoolExecutor
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


@unittest.skipUnless(os.name == "nt", "native Windows file semantics")
class WindowsFilesTest(unittest.TestCase):
    def test_publication_is_exclusive_and_complete(self):
        import windows_files as files
        with tempfile.TemporaryDirectory() as temp:
            target = Path(temp) / "results"
            def publish(value):
                try:
                    files.publish_new(str(target), value)
                    return value
                except FileExistsError:
                    return None
            values = [bytes([i]) * 8192 for i in range(8)]
            with ThreadPoolExecutor(max_workers=8) as pool:
                winners = [v for v in pool.map(publish, values) if v is not None]
            self.assertEqual(len(winners), 1)
            self.assertEqual(files.read_raw(str(target), 8192), winners[0])
            self.assertEqual(list(Path(temp).iterdir()), [target])

    def test_published_names_end_at_the_intended_utf16_boundary(self):
        import windows_files as files
        with tempfile.TemporaryDirectory() as temp:
            for length in range(1, 32):
                path = Path(temp) / ("한" * length + ".jsonl")
                files.publish_new(str(path), b"payload")
                self.assertEqual(path.read_bytes(), b"payload")
            self.assertEqual(len(list(Path(temp).iterdir())), 31)

    def test_refuses_junction_and_ambiguous_names(self):
        import windows_files as files
        with tempfile.TemporaryDirectory() as temp:
            root = Path(temp)
            original, alias = root / "original", root / "alias"
            original.mkdir()
            (original / "known").write_bytes(b"unchanged")
            subprocess.run(["cmd.exe", "/d", "/c", "mklink", "/J", str(alias), str(original)],
                           capture_output=True, check=True, creationflags=subprocess.CREATE_NO_WINDOW)
            with self.assertRaises(OSError):
                files.read_raw(str(alias / "known"), 20)
            with self.assertRaises(OSError):
                files.publish_new(str(alias / "new"), b"forbidden")
            self.assertEqual(list(original.iterdir()), [original / "known"])
            for name in ["relative", r"C:relative", r"\\server\share\input", str(root / "foo:stream"),
                         str(root / "NUL"), str(root / ".." / "escape")]:
                with self.subTest(name=name), self.assertRaises(ValueError):
                    files.read_raw(name, 20)
