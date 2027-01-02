import os
import tempfile
import unittest
from pathlib import Path

from sync_release import START, END, IMAGE, PENDING, PENDING_TEXT, downloads, sync

ROOT = Path(__file__).resolve().parents[2]
TAG = "v27.1.10"
ASSETS = {
    "compose.ghcr.yaml", "SHA256SUMS",
    "filebrowser-v27.1.10-linux-amd64.tar.gz",
    "filebrowser-v27.1.10-linux-arm64.tar.gz",
    "filebrowser-v27.1.10-windows-amd64.zip",
}


class SyncReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(tmp.name)
        self.files = (Path("README.md"), Path("compose.ghcr.yaml"))
        self.seed("v27.1.9")

    def seed(self, tag):
        section = PENDING_TEXT if tag == PENDING else downloads(tag)[0]
        readme = (ROOT / self.files[0]).read_text(encoding="utf-8")
        before, rest = readme.split(START)
        _, after = rest.split(END)
        self.files[0].write_text(f"{before}{START}\n{section}\n{END}{after}", encoding="utf-8")
        compose = (ROOT / self.files[1]).read_text(encoding="utf-8")
        image = next(line for line in compose.splitlines() if line.startswith("    image: "))
        self.files[1].write_text(compose.replace(image, f"    image: {IMAGE}:{tag}"), encoding="utf-8")

    def test_first_rust_release(self):
        self.seed(PENDING)
        sync(TAG, ASSETS)
        readme, config = self.contents()
        self.assertIn(downloads(TAG)[0], readme)
        self.assertIn(f"{IMAGE}:{TAG}", config)
        self.assertNotIn(PENDING, config)

    def test_transition_from_suffixed_release(self):
        self.seed("v1.0.0-hy")
        for invalid in ("v0.9.9", "v27.1.3-hy"):
            with self.assertRaises(ValueError):
                sync(invalid, downloads(invalid)[1])
        tag = "v27.1.3"
        sync(tag, downloads(tag)[1])
        self.assertIn(downloads(tag)[0], self.contents()[0])
        self.assertIn(f"{IMAGE}:{tag}", self.contents()[1])

    def test_real_checkout(self):
        for path in self.files:
            path.write_bytes((ROOT / path).read_bytes())
        tag = "v99.12.31"
        sync(tag, downloads(tag)[1])
        self.assertIn(downloads(tag)[0], self.contents()[0])

    def contents(self):
        return [path.read_text(encoding="utf-8") for path in self.files]

    def test_real_examples_and_idempotence(self):
        expected = [text.replace("v27.1.9", TAG) for text in self.contents()]
        history = "\nHistorical v27.1.9, v27.1.2 and ghcr.io/other/image:v27.1.9\n"
        history += ("[archive]: https://github.com/forthedreamhy/filebrowser/releases/download/"
                    "v27.1.9/filebrowser-v27.1.9-linux-amd64.tar.gz\n")
        with self.files[0].open("a", encoding="utf-8") as file:
            file.write(history)
        expected[0] += history
        sync(TAG, ASSETS)
        self.assertEqual(self.contents(), expected)
        sync(TAG, ASSETS)
        self.assertEqual(self.contents(), expected)

    def test_bad_release_leaves_both_files_untouched(self):
        original = self.contents()
        with self.assertRaisesRegex(ValueError, "Refusing to downgrade"):
            sync("v27.1.8", ASSETS)
        for tag in ("v27.1.11-rc", "v27.1.011", "latest"):
            with self.subTest(tag=tag), self.assertRaisesRegex(ValueError, "Invalid HY version"):
                sync(tag, ASSETS)
        for asset in ASSETS:
            with self.subTest(asset=asset), self.assertRaises(ValueError):
                sync(TAG, ASSETS - {asset})
        self.assertEqual(self.contents(), original)

    def test_inconsistent_or_missing_pins(self):
        original = self.contents()
        for index, old, new in ((0, "HY Rust v27.1.9", "**HY v27.2.1**"),
                                (0, "releases/download", "other=https"),
                                (0, "[compose.ghcr.yaml]", "[archive]: "),
                                (1, "image: ghcr.io", "image: example.org")):
            with self.subTest(old=old):
                path = self.files[index]
                path.write_text(original[index].replace(old, new, 1), encoding="utf-8")
                before = self.contents()
                with self.assertRaises(ValueError):
                    sync(TAG, ASSETS)
                self.assertEqual(self.contents(), before)
                path.write_text(original[index], encoding="utf-8")
