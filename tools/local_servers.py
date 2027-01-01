"""Loopback HTTP servers for disposable Go/Rust fixtures only."""
from legacy import legacy_dir
import json
import os
import socket
import subprocess
import time
from contextlib import contextmanager
from http.client import HTTPConnection
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RUST = ROOT / "target/release/filebrowser-hy"
PASSWORD = "Example-For-Fixture"


def client(port, prefix="", timeout=30):
    def call(method, url, token="", body=None, **headers):
        if token:
            headers["X-Auth"] = token
        if isinstance(body, dict):
            headers["Content-Type"] = "application/json"
            body = json.dumps(body).encode()
        conn = HTTPConnection("127.0.0.1", port, timeout=timeout)
        try:
            conn.request(method, prefix + url, body, headers)
            resp = conn.getresponse()
            return resp.status, resp.read(), resp.headers
        finally:
            conn.close()

    call.port = port
    return call


@contextmanager
def server(cmd, root, prefix=""):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]

    call = client(port, prefix)
    args = [*cmd, "-r", root, "-a", "127.0.0.1", "-p", str(port)]
    if prefix:
        args += ["-b", prefix]
    with subprocess.Popen(args, cwd=root.parent, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            for _ in range(120):
                try:
                    if call("GET", "/health")[0] == 200:
                        break
                except ConnectionRefusedError:
                    assert proc.poll() is None, "startup failed"
                    time.sleep(0.05)
            else:
                raise TimeoutError("startup failed")
            call.pid = proc.pid
            call.process = proc
            yield call
        finally:
            proc.terminate()
            proc.wait(timeout=10)


def isolated():
    os.chdir(ROOT)
    for name in list(os.environ):
        if name.startswith("FB_"):
            del os.environ[name]


def pair(tmp, rust=RUST):
    """Build Go once, migrate a copy before either server can change the fixture."""
    old, new, go = tmp / "old.db", tmp / "state.json", tmp / "reference"
    subprocess.run(["go", "build", "-o", go, "."], cwd=legacy_dir(), check=True)
    subprocess.run(["go", "run", "tools/fixture.go", old], cwd=legacy_dir(), check=True)
    subprocess.run([rust, "-d", new, "migrate", old], check=True)
    for name, cmd in [("go", [go, "-d", old]),
                      ("rust", [rust, "-d", new, "serve", "--frontend", ROOT / "frontend/dist"])]:
        root = tmp / name / "data"
        for directory in ("member", "team", "readonly"):
            (root / directory).mkdir(parents=True)
        yield name, cmd, root


def login(call, name="member"):
    status, token, _ = call("POST", "/api/login", body={"username": name, "password": PASSWORD})
    assert status == 200, (name, status)
    return token.decode()
