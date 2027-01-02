"""Build bilingual HY release notes from published tags on stdin and local Git history."""

import re
import subprocess
import sys
from datetime import date
from html import escape
from pathlib import Path
from tempfile import TemporaryDirectory

REPO = "https://github.com/forthedreamhy/filebrowser"
VERSION = re.compile(r"v([0-9]{2})\.([1-9][0-9]?)\.([1-9][0-9]?)")
CHINESE = re.compile(r"[\u3400-\u9fff]")
IDENTIFIER = re.compile(r"\b(?:File Browser HY|GHCR|main|latest|v\d+\.\d+\.\d+(?:-hy)?)\b")
GROUPS = {
    "!": ("不兼容变更", "Breaking changes"),
    "feat": ("新功能", "Features"),
    "fix": ("问题修复", "Bug fixes"),
    "perf": ("性能优化", "Performance"),
    "docs": ("文档", "Documentation"),
    "other": ("其他改进", "Other changes"),
}


def git(*args):
    return subprocess.check_output(["git", *args], encoding="utf-8", errors="replace")


def version(name):
    match = VERSION.fullmatch(name)
    if not match:
        raise ValueError(f"Invalid HY version: {name}")
    year, month, day = map(int, match.groups())
    try:
        return date(2000 + year, month, day)
    except ValueError as exc:
        raise ValueError(f"Invalid HY version: {name}") from exc


def calendar_tags(tags):
    for tag in tags:
        try:
            version(tag)
        except ValueError:
            continue
        yield tag


def published_version(tag):
    # The last suffixed release remains the baseline for the new series.
    return date.min if tag == "v1.0.0-hy" else version(tag)


def previous_release(tag, published):
    current = version(tag)
    merged = git("tag", "--merged", f"refs/tags/{tag}", "--list", "v*").splitlines()
    candidates = set(merged).intersection(published)
    earlier = (t for t in calendar_tags(candidates) if version(t) < current)
    baseline = "v1.0.0-hy" if "v1.0.0-hy" in candidates else None
    return max(earlier, key=version, default=baseline)


def changes(previous, tag):
    ref = f"refs/tags/{tag}"
    # For the first HY release, don't import the entire upstream project's history.
    revisions = [f"refs/tags/{previous}..{ref}"] if previous else ["-1", ref]
    log = git("log", "--no-merges", "--format=%H%x00%ae%x00%s", *revisions, "--")
    for record in log.split("\n"):
        if not record:
            continue
        sha, author, subject = record.split("\0", 2)
        if (author == "41898282+github-actions[bot]@users.noreply.github.com"
                and re.fullmatch(r"docs\(deploy\): sync examples for " + VERSION.pattern, subject)):
            continue
        match = re.match(r"^([a-z]+)(?:\([^)]+\))?(!?):\s+(.+)$", subject)
        group = "other"
        if match:
            kind, breaking, subject = match.groups()
            group = breaking or (kind if kind in GROUPS else "other")
        yield sha, group, subject


def plain(text):
    # Neither a commit subject nor a translation may insert Markdown or mentions.
    text = escape(" ".join(text.split()), quote=False).replace("@", "&#64;")
    return re.sub(r"([\\`*_\[\]~|])", r"\\\1", text)


def render(tag, previous, commits, translate):
    groups = {key: [] for key in GROUPS}
    for sha, group, subject in commits:
        if CHINESE.search(subject):
            pair = (subject, translate(subject, "英文"))
        else:
            pair = (translate(subject, "简体中文"), subject)
        groups[group].append((sha, pair))

    lines = []
    if previous:
        lines.append(f"[{previous} → {tag}]({REPO}/compare/{previous}...{tag})")
    for language, heading in enumerate(("更新说明", "What's changed")):
        lines.extend(("", f"## {heading}"))
        if not any(groups.values()):
            empty = ("没有新的非合并提交。", "No new non-merge commits.")
            lines.extend(("", empty[language]))
        for key, items in groups.items():
            if not items:
                continue
            lines.extend(("", f"### {GROUPS[key][language]}", ""))
            for sha, pair in items:
                lines.append(f"- {plain(pair[language])} ([{sha[:8]}]({REPO}/commit/{sha}))")
    return "\n".join(lines).strip()


def translate(subject, target, directory):
    subject = IDENTIFIER.sub(r"`\g<0>`", subject.replace("`", ""))
    prompt = f"请将以下 Git 提交信息翻译成{target}。保留反引号内原文，直接返回翻译。\n\n{subject}"
    result = subprocess.check_output(
        ["./llama-completion", "-m", "translate.gguf", "--no-warmup", "--jinja",
         "-ngl", "0", "-n", "150", "-c", "1024", "--temp", "0", "--no-display-prompt",
         "--no-escape", "--color", "off", "-st", "-p", prompt],
        cwd=directory, stdin=subprocess.DEVNULL, stderr=subprocess.PIPE,
        encoding="utf-8", timeout=60,
    ).strip().removesuffix("[end of text]").replace("`", "").strip()
    if not result or "\n" in result or "[end of text]" in result:
        raise ValueError("Expected a single translated commit title")
    return result


if __name__ == "__main__":
    tag = sys.argv[1]
    previous = previous_release(tag, sys.stdin.read().splitlines())
    commits = list(changes(previous, tag))
    with TemporaryDirectory() as directory:
        if commits:
            setup = Path(__file__).with_name("prepare-translator.sh")
            subprocess.run(["bash", setup, directory], check=True, stdout=sys.stderr)
        print(render(tag, previous, commits, lambda text, lang: translate(text, lang, directory)))
