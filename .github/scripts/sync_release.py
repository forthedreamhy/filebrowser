"""Pin main's deployment examples to a verified HY release. Read uploaded asset names on stdin."""

import re
import sys
from pathlib import Path

from release_notes import REPO, VERSION, version

IMAGE = "ghcr.io/forthedreamhy/filebrowser"
COMPOSE = re.compile(rf"^    image: {re.escape(IMAGE)}:{VERSION.pattern}$", re.MULTILINE)
# Only the deployment examples and their named references follow the latest release.
EXAMPLE = re.compile(
    rf"\*\*HY {VERSION.pattern}\*\*|"
    rf"^release={re.escape(REPO)}/releases/download/\S+|"
    rf"^(?:docker pull | +){re.escape(IMAGE)}:\S+|"
    r"^git switch --detach refs/tags/\S+|"
    r"^(?:\| [^|]+ \| \[|\$archive = ')filebrowser-\S+|"
    r"^\[(?:release|source|security|cli|notices|license|linux64|linuxarm|win64|compose|sums)\]: "
    rf"{re.escape(REPO)}/\S+",
    re.MULTILINE,
)


def sync(tag, assets):
    target = version(tag)

    def replace_version(match):
        prior = match[0]
        if version(prior) > target:
            raise ValueError(f"Refusing to downgrade {prior} to {tag}")
        return tag

    def update_example(match):
        # Archive links contain the tag in both the download directory and filename.
        return VERSION.sub(replace_version, match[0])

    compose = Path("compose.ghcr.yaml")
    readme = Path("README.md")
    original = compose.read_text(encoding="utf-8")
    text = readme.read_text(encoding="utf-8")
    config, count = COMPOSE.subn(update_example, original)
    if count != 1:
        raise ValueError("Expected one pinned HY Compose image")
    updated = EXAMPLE.sub(update_example, text)
    download = f"{REPO}/releases/download/{tag}"
    for marker in (f"**HY {tag}**", f"release={download}", f"{IMAGE}:{tag}"):
        if updated.count(marker) != 2:
            raise ValueError(f"Check README deployment examples for {marker}")
    files = {
        "compose": "compose.ghcr.yaml",
        "sums": "SHA256SUMS",
        "linux64": f"filebrowser-{tag}-linux-amd64.tar.gz",
        "linuxarm": f"filebrowser-{tag}-linux-arm64.tar.gz",
        "win64": f"filebrowser-{tag}-windows-amd64.zip",
    }
    lines = updated.splitlines()
    for label, name in files.items():
        if name not in assets or f"[{label}]: {download}/{name}" not in lines:
            raise ValueError(f"Missing release asset or README link: {name}")

    if original != config:
        compose.write_text(config, encoding="utf-8")
    if text != updated:
        readme.write_text(updated, encoding="utf-8")


if __name__ == "__main__":
    sync(sys.argv[1], set(sys.stdin.read().splitlines()))
