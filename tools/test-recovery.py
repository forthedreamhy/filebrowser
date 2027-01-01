"""Crash only child processes started here. Every database, directory and port is disposable."""
import json
import socket
import subprocess
import tempfile
import time
from contextlib import ExitStack, contextmanager
from pathlib import Path

from local_servers import client, isolated, login, pair, server
from upload_cases import patch, pending


@contextmanager
def redis(directory, port):
    command = ["redis-server", "--bind", "127.0.0.1", "--port", str(port), "--dir", directory,
               "--save", "", "--appendonly", "yes", "--appendfsync", "always"]
    with subprocess.Popen(command, stdout=subprocess.DEVNULL) as proc:
        try:
            for _ in range(150):
                try:
                    with socket.create_connection(("127.0.0.1", port), 1) as s:
                        s.sendall(b"PING\r\n")
                        if s.recv(128).startswith(b"+PONG"):
                            break
                except OSError:
                    pass
                assert proc.poll() is None
                time.sleep(.02)
            else:
                raise TimeoutError("fixture Redis failed to start")
            yield proc
        finally:
            proc.terminate()
            proc.wait(timeout=10)


def kill(proc):
    assert proc.poll() is None
    proc.kill()
    assert proc.wait(timeout=10) == -9


def begin(call, token, url):
    assert call("POST", url, token, **{"Upload-Length": "8"})[0] == 201
    assert patch(call, token, url, 0, b"old")[0] == 204


def local(cmd, root):
    # Fill all eight original request slots with stalled transfers, then
    # exercise status, a different file, and a durable state change.
    with server(cmd, root) as call, ExitStack() as stack:
        token = login(call)
        assert call("POST", "/api/resources/kept", token, b"stable")[0] == 200
        urls = [f"/api/tus/local-{i}" for i in range(8)]
        for url in urls:
            begin(call, token, url)
        for url in urls:
            stack.enter_context(pending(call, token, url))
        fast = client(call.port, timeout=5)
        assert fast("HEAD", urls[0], token)[0] == 423
        assert fast("GET", "/api/raw/kept", token)[:2] == (200, b"stable")
        code, data, _ = fast("POST", "/api/share/kept", token, {})
        assert code == 200
        link = json.loads(data)["hash"]
        kill(call.process)
    with server(cmd, root) as call:
        token = login(call)
        assert call("GET", "/api/raw/kept", token)[:2] == (200, b"stable")
        assert call("GET", "/api/public/share/" + link)[0] == 200
        assert all(call("HEAD", url, token)[0] == 404 for url in urls)
        assert call("POST", urls[0] + "?override=true", token, **{"Upload-Length": "4"})[0] == 201
        assert patch(call, token, urls[0], 0, b"done")[0] == 204
        assert call("GET", "/api/raw/local-0", token)[:2] == (200, b"done")
        team = call("POST", "/api/teams/7/switch", token)
        assert team[0] == 200
        assert call("GET", "/api/resources/", team[1].decode())[0] == 200


def published_before_cleanup(call, token, root, uploads, port):
    # Recreate the exact disk/metadata boundary after a successful rename
    # and before DEL, using only this fixture's private AOF-backed Redis.
    url = "/api/tus/published"
    begin(call, token, url)
    stage, = uploads.iterdir()
    key = "filebrowser:rust:upload:" + stage.name.split(".")[0]
    cli = ["redis-cli", "-h", "127.0.0.1", "-p", str(port), "--raw"]
    entry = json.loads(subprocess.check_output([*cli, "GET", key]))
    assert entry["committed"] == 3 and entry["length"] == 8
    target = root / "member/published"
    target.write_bytes(b"oldfinal")
    info = target.stat()
    seconds, nanos = divmod(info.st_mtime_ns, 10**9)
    entry["publishing"] = [info.st_dev, info.st_ino, seconds, nanos]
    result = subprocess.check_output([*cli, "-x", "SET", key], input=json.dumps(entry).encode())
    assert result.strip() == b"OK"
    assert call("HEAD", url, token)[0] == 404
    assert call("GET", "/api/raw/published", token)[:2] == (200, b"oldfinal")
    assert not stage.exists()
    assert subprocess.check_output([*cli, "EXISTS", key]).strip() == b"0"


def shared(engine, cmd, root):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    directory = root.parent / "redis"
    directory.mkdir()
    args = [*cmd, "--redisCacheUrl", f"redis://127.0.0.1:{port}"]
    url = "/api/tus/restart"
    with redis(directory, port) as cache, server(args, root) as call:
        token = login(call)
        begin(call, token, url)
        with pending(call, token, url):
            kill(call.process)
            kill(cache)
    if engine == "rust":
        # Model a writer killed during a disk append before its Redis
        # checkpoint. Even a tail reaching the declared size is uncommitted.
        uploads = Path(str(cmd[2]) + ".uploads")
        stage, = uploads.iterdir()
        assert stage.read_bytes() == b"old"
        with stage.open("ab") as f:
            f.write(b"stale")
    with redis(directory, port), server(args, root) as a, ExitStack() as stack:
        # BoltDB takes an exclusive lock. The Rust service also supports two
        # instances reading the same state file under its transaction lock.
        b = stack.enter_context(server(args, root)) if engine == "rust" else a
        token = login(a)
        status, _, headers = b("HEAD", url, token)
        assert status == 200 and headers["Upload-Offset"] == "3", (status, headers)
        assert patch(b, token, url, 3, b"final")[0] == 204
        assert a("GET", "/api/raw/restart", token)[:2] == (200, b"oldfinal")
        assert a("HEAD", url, token)[0] == 404
        if engine == "rust":
            kill(b.process)
            assert a("GET", "/api/raw/restart", token)[:2] == (200, b"oldfinal")
            published_before_cleanup(a, token, root, uploads, port)
            print("Rust cross-instance resume and post-rename recovery passed", flush=True)


if __name__ == "__main__":
    isolated()
    with tempfile.TemporaryDirectory() as folder:
        for name, command, files in pair(Path(folder)):
            local(command, files)
            print(name, "local restart and stalled uploads passed", flush=True)
            shared(name, command, files)
            print(name, "Redis restart and resume passed", flush=True)
