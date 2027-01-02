"""Pin Compose and the bounded README download section after publishing a Rust release."""
from pathlib import Path
import re
import sys

from release_notes import REPO, VERSION, version

IMAGE = "ghcr.io/forthedreamhy/filebrowser"
PENDING = "${HY_TAG:?Set HY_TAG to a published Rust release}"
START = "<!-- hy-release -->"
END = "<!-- /hy-release -->"
PENDING_TEXT = ("首次 Rust 发布前请从源码构建。历史发布包使用 Go。\n\n"
                "Build from source until the first Rust release. Earlier releases use Go.")


def downloads(tag):
    files = ["compose.ghcr.yaml", "SHA256SUMS", f"filebrowser-{tag}-linux-amd64.tar.gz",
             f"filebrowser-{tag}-linux-arm64.tar.gz", f"filebrowser-{tag}-windows-amd64.zip"]
    body = [f"**[HY Rust {tag}]({REPO}/releases/tag/{tag})** · `{IMAGE}:{tag}`", ""]
    body.extend(f"- [{file}]({REPO}/releases/download/{tag}/{file})" for file in files)
    return "\n".join(body), set(files)


def sync(tag, assets):
    target = version(tag)
    compose, readme = Path("compose.ghcr.yaml"), Path("README.md")
    original = compose.read_text(encoding="utf-8")
    text = readme.read_text(encoding="utf-8")
    pins = re.findall(rf"^    image: {re.escape(IMAGE)}:(.+)$", original, re.MULTILINE)
    if len(pins) != 1 or text.count(START) != 1 or text.count(END) != 1:
        raise ValueError("Expected one Compose image and one README release section")
    prior = pins[0]
    before, section = text.split(START)
    current, after = section.split(END)
    reset = (prior, tag) == ("v4.0.0-hy", "v1.0.0-hy")
    if prior != PENDING and version(prior) > target and not reset:
        raise ValueError(f"Refusing to downgrade {prior} to {tag}")
    expected = PENDING_TEXT if prior == PENDING else downloads(prior)[0]
    if current.strip() != expected:
        raise ValueError("README and Compose versions differ")
    updated, required = downloads(tag)
    if missing := required - assets:
        raise ValueError(f"Missing release assets: {sorted(missing)}")
    if tag != prior:
        compose.write_text(original.replace(f"{IMAGE}:{prior}", f"{IMAGE}:{tag}"), encoding="utf-8")
        readme.write_text(f"{before}{START}\n{updated}\n{END}{after}", encoding="utf-8")


if __name__ == "__main__":
    sync(sys.argv[1], set(sys.stdin.read().splitlines()))
