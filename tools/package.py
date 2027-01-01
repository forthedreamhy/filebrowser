"""Build and smoke-test a portable HY archive from the native release binary and Vue build."""
import argparse
from pathlib import Path
import platform
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

from local_servers import ROOT, isolated, server


def smoke(folder, binary, tag):
    exe = folder / binary
    version = subprocess.check_output([exe, "version"], text=True).strip()
    assert version == f"File Browser HY Rust {tag}", version
    root = folder / "files"
    root.mkdir()
    db = folder / "state.json"
    cmd = [exe, "-d", db]
    output = subprocess.check_output([*cmd, "init"], text=True)
    password = output.strip().split(": ", 1)[1]
    for first in (True, False):
        with server([*cmd, "serve"], root) as request:
            status, page, _ = request("GET", "/")
            assert status == 200 and b'id="app"' in page
            status, token, _ = request("POST", "/api/login", body={"username": "admin", "password": password})
            assert status == 200, status
            token = token.decode()
            if first:
                for path, body in (("folder/", b""), ("folder/test.txt", b"portable")):
                    status, _, _ = request("POST", "/api/resources/" + path, token, body)
                    assert 200 <= status < 300, (path, status)
            assert request("GET", "/api/raw/folder/test.txt", token)[:2] == (200, b"portable")


def package(binary, tag, out):
    arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64"}[platform.machine().lower()]
    system = {"win32": "windows", "linux": "linux"}[sys.platform]
    name = "filebrowser-hy" + (".exe" if system == "windows" else "")
    fmt = "zip" if system == "windows" else "gztar"
    assert (ROOT / "frontend/dist/public/index.html").is_file(), "Build Vue first"
    out.mkdir(parents=True, exist_ok=True)
    with TemporaryDirectory() as tmp:
        stage = Path(tmp) / "stage"
        stage.mkdir()
        shutil.copy2(binary, stage / name)
        shutil.copytree(ROOT / "frontend/dist", stage / "frontend/dist")
        for doc in ("LICENSE", "frontend/public/vendor/archive-NOTICES.txt", "docs/rust.zh-CN.md"):
            shutil.copy(ROOT / doc, stage)
        archive = shutil.make_archive(str(out / f"filebrowser-{tag}-{system}-{arch}"), fmt, stage)
        unpacked = Path(tmp) / "verify"
        shutil.unpack_archive(archive, unpacked)
        smoke(unpacked, name, tag)
        print(f"Verified {archive}")


if __name__ == "__main__":
    isolated()
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("tag")
    parser.add_argument("--binary", type=Path, default=ROOT / "target/release" / (
        "filebrowser-hy.exe" if sys.platform == "win32" else "filebrowser-hy"))
    parser.add_argument("--out", type=Path, default=ROOT / "dist/hy")
    args = parser.parse_args()
    package(args.binary, args.tag, args.out)
