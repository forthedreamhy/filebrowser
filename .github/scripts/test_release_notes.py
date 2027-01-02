import os
import tempfile
import unittest
from unittest.mock import patch

import release_notes as notes


class ReleaseNotesTest(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.addCleanup(os.chdir, os.getcwd())
        os.chdir(tmp.name)
        notes.git("init", "-q", "-b", "main")
        notes.git("config", "user.name", "Release test")
        notes.git("config", "user.email", "release@example.invalid")
        notes.git("commit", "-q", "--allow-empty", "-m", "Before HY")
        notes.git("tag", "v27.1.2")

    def test_published_ancestor_and_exact_range(self):
        notes.git("tag", "-a", "v27.1.10", "-m", "Stable")
        notes.git("switch", "-q", "-c", "other")
        notes.git("commit", "-q", "--allow-empty", "-m", "Unrelated change")
        notes.git("tag", "v27.1.11")
        notes.git("switch", "-q", "main")
        notes.git("switch", "-q", "-c", "preview")
        notes.git("commit", "-q", "--allow-empty", "-m", "fix(preview): 修复预览")
        notes.git("tag", "v27.1.12")  # No published release
        notes.git("switch", "-q", "main")
        notes.git("merge", "-q", "--no-ff", "preview", "-m", "Merge preview")
        notes.git("commit", "-q", "--allow-empty", "-m", "feat: Add search")
        notes.git("tag", "-a", "v27.2.1", "-m", "New")
        notes.git("commit", "-q", "--allow-empty", "-m", "After tag")
        published = ["v27.1.2", "v27.1.10", "v27.1.11", "v27.2.1", "v28.1.1"]
        start = notes.previous_release("v27.2.1", published)
        self.assertEqual(start, "v27.1.10")
        commits = list(notes.changes(start, "v27.2.1"))
        self.assertEqual([(g, s) for _, g, s in commits], [("feat", "Add search"), ("fix", "修复预览")])
        translations = {("Add search", "简体中文"): "新增搜索", ("修复预览", "英文"): "Fix preview"}
        body = notes.render("v27.2.1", start, commits, lambda s, lang: translations[s, lang])
        zh, en = body.split("## What's changed")
        self.assertIn("compare/v27.1.10...v27.2.1", zh)
        self.assertIn("新增搜索", zh)
        self.assertIn("修复预览", zh)
        self.assertIn("Add search", en)
        self.assertIn("Fix preview", en)
        self.assertEqual(body.count("/commit/"), 4)

    def test_first_release_and_unchanged_tag(self):
        notes.git("commit", "-q", "--allow-empty", "-m", "fix!: Change API")
        notes.git("tag", "v28.1.1")
        notes.git("tag", "v28.1.2")
        self.assertIsNone(notes.previous_release("v28.1.1", []))
        self.assertEqual([c[1:] for c in notes.changes(None, "v28.1.1")], [("!", "Change API")])
        commits = list(notes.changes("v28.1.1", "v28.1.2"))
        body = notes.render("v28.1.2", "v28.1.1", commits, self.fail)
        self.assertIn("没有新的非合并提交", body)
        self.assertIn("No new non-merge commits", body)

    def test_omit_only_automated_example_updates(self):
        title = "docs(deploy): sync examples for v27.1.2"
        notes.git("commit", "-q", "--allow-empty", "-m", title)
        notes.git("config", "user.email", "41898282+github-actions[bot]@users.noreply.github.com")
        notes.git("commit", "-q", "--allow-empty", "-m", title)
        notes.git("commit", "-q", "--allow-empty", "-m", "docs: Explain backups")
        notes.git("tag", "v27.1.3")
        commits = list(notes.changes("v27.1.2", "v27.1.3"))
        self.assertEqual([c[2] for c in commits], ["Explain backups", "sync examples for v27.1.2"])

    def test_last_suffixed_release_is_a_valid_baseline(self):
        notes.git("tag", "v1.0.0-hy")
        notes.git("tag", "v27.1.3")
        notes.git("tag", "v27.1.4")
        self.assertEqual(notes.previous_release("v27.1.3", ["v1.0.0-hy"]), "v1.0.0-hy")
        self.assertEqual(notes.previous_release("v27.1.4", ["v1.0.0-hy", "v27.1.3"]), "v27.1.3")
        with self.assertRaises(ValueError):
            notes.version("v27.1.4-hy")

    def test_calendar_versions(self):
        valid = ["v27.1.2", "v27.10.3", "v28.2.29"]
        invalid = ["v27.2.29", "v27.4.31", "v27.13.1", "v27.01.2", "v27.1.02",
                   "v2027.1.2", "v27.1.2-hy", "v27.1.0", "v2.0.0"]
        self.assertEqual(list(notes.calendar_tags(invalid + valid)), valid)
        self.assertGreater(notes.version("v27.10.1"), notes.version("v27.9.30"))
        for tag in invalid:
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                notes.version(tag)

    def test_unsafe_markup(self):
        text = notes.plain("![img](link) @team <tag>\n## injected")
        for fragment in ("![", "@team", "<tag>", "\n"):
            self.assertNotIn(fragment, text)

    @patch("release_notes.subprocess.check_output")
    def test_translation_output(self, run):
        run.return_value = "新增搜索 [end of text]\n"
        self.assertEqual(notes.translate("Add search", "简体中文", "."), "新增搜索")
        for response in ("", "[end of text]", "line one\nline two"):
            run.return_value = response
            with self.assertRaises(ValueError):
                notes.translate("新增搜索", "英文", ".")
