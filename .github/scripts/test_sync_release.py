import os
import tempfile
import unittest
from pathlib import Path

from sync_release import START, END, IMAGE, PENDING, PENDING_TEXT, downloads, sync

ROOT = Path(__file__).resolve().parents[2]
TAG = "v3.0.10-hy"
ASSETS = {
    "compose.ghcr.yaml", "SHA256SUMS",
    "filebrowser-v3.0.10-hy-linux-amd64.tar.gz",
    "filebrowser-v3.0.10-hy-linux-arm64.tar.gz",
    "filebrowser-v3.0.10-hy-windows-amd64.zip",
}


class SyncReleaseTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(tmp.name)
        self.files = (Path("README.md"), Path("compose.ghcr.yaml"))
        self.seed("v3.0.9-hy")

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

    def test_version_reset(self):
        self.seed("v4.0.0-hy")
        with self.assertRaisesRegex(ValueError, "Refusing to downgrade"):
            sync("v1.0.1-hy", downloads("v1.0.1-hy")[1])
        tag = "v1.0.0-hy"
        sync(tag, downloads(tag)[1])
        self.assertIn(downloads(tag)[0], self.contents()[0])
        self.assertIn(f"{IMAGE}:{tag}", self.contents()[1])

    def test_real_checkout(self):
        for path in self.files:
            path.write_bytes((ROOT / path).read_bytes())
        tag = "v99999.0.0-hy"
        sync(tag, downloads(tag)[1])
        self.assertIn(downloads(tag)[0], self.contents()[0])

    def contents(self):
        return [path.read_text(encoding="utf-8") for path in self.files]

    def test_real_examples_and_idempotence(self):
        expected = [text.replace("v3.0.9-hy", TAG) for text in self.contents()]
        history = "\nHistorical v3.0.9-hy, v3.0.2-hy and ghcr.io/other/image:v3.0.9-hy\n"
        history += ("[archive]: https://github.com/forthedreamhy/filebrowser/releases/download/"
                    "v3.0.9-hy/filebrowser-v3.0.9-hy-linux-amd64.tar.gz\n")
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
            sync("v3.0.8-hy", ASSETS)
        for tag in ("v3.0.11-hy-rc", "v3.0.011-hy", "latest"):
            with self.subTest(tag=tag), self.assertRaisesRegex(ValueError, "Invalid HY version"):
                sync(tag, ASSETS)
        for asset in ASSETS:
            with self.subTest(asset=asset), self.assertRaises(ValueError):
                sync(TAG, ASSETS - {asset})
        self.assertEqual(self.contents(), original)

    def test_inconsistent_or_missing_pins(self):
        original = self.contents()
        for index, old, new in ((0, "HY Rust v3.0.9-hy", "**HY v3.1.0-hy**"),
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
