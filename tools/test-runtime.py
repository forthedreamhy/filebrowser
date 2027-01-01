"""Local feature tests. Requires redis-server, openssl, Node 24 and the release build."""
import base64
import http.client
import json
import os
import socket
import ssl
import subprocess
import tempfile
import time
from contextlib import contextmanager
from pathlib import Path

from local_servers import client
from upload_cases import interrupted, paused

ROOT = Path(__file__).resolve().parents[1]
BIN = ROOT / "target/release/filebrowser-hy"
PASSWORD = "Local-Fixture-2027"


def cli(*args):
    return subprocess.run([BIN, "-d", db, *args], check=True, text=True, stdout=subprocess.PIPE).stdout


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


@contextmanager
def process(cmd, **kwargs):
    with subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, text=True, **kwargs) as proc:
        try:
            yield proc
        finally:
            proc.terminate()
            proc.wait(timeout=10)


@contextmanager
def serving(*args):
    port = free_port()
    command = [BIN, "-d", db, "serve", "--root", root]
    if "--socket" not in args:
        command += ["--listen", f"127.0.0.1:{port}"]
    with process([*command, *args]) as proc:
        line = proc.stderr.readline().strip()
        assert line.startswith("Listening on "), line
        yield port


def request(port, method, url, token="", body=None, status=200, return_headers=False, **headers):
    conn = http.client.HTTPConnection("127.0.0.1", port, timeout=10)
    if token:
        headers["X-Auth"] = token
    if isinstance(body, dict):
        body = json.dumps(body)
    try:
        conn.request(method, url, body, headers)
        response = conn.getresponse()
        data = response.read()
        assert response.status == status, (method, url, response.status, status)
        if return_headers or response.status == 201 or method == "HEAD":
            return response.headers
        return data
    finally:
        conn.close()


def login(port, **headers):
    return request(port, "POST", "/api/login", body={"username": "admin", "password": PASSWORD}, **headers).decode()


def claims(token):
    return json.loads(base64.urlsafe_b64decode(token.split(".")[1] + "==="))["user"]


def authentication():
    cli("config", "set", "--auth.method", "proxy", "--auth.header", "X-User", "--createUserDir")
    with serving() as port:
        request(port, "POST", "/api/login", status=403)
        token = login(port, **{"X-User": "member"})
        user = claims(token)
        assert user["username"] == "member" and user["lockPassword"]
        assert not user["perm"]["admin"] and not user["perm"]["execute"]
        assert (root / "users/member").is_dir()
        rotated = request(port, "POST", "/api/renew", token)
        assert request(port, "POST", "/api/renew", token) == rotated
    with serving() as port:
        request(port, "GET", "/api/resources/", rotated.decode())
    cli("config", "set", "--auth.method", "noauth")
    with serving() as port:
        assert claims(login(port))["id"] == 1
    hook = temp / "auth.py"
    hook.write_text("print('hook.action=auth\\nuser.scope=/hooks\\nuser.perm.download=true')\n")
    cli("config", "set", "--auth.method", "hook", "--auth.command", f"python3 {hook}")
    with serving() as port:
        data = {"username": "from-hook", "password": PASSWORD}
        t = request(port, "POST", "/api/login", body=data).decode()
        assert claims(t)["username"] == "from-hook" and (root / "hooks").is_dir()
        hook.write_text("print('hook.action=block')\n")
        request(port, "POST", "/api/login", body=data, status=403)
        hook.write_text("print('hook.action=pass')\n")
        login(port)
    cli("config", "set", "--auth.method", "json", "--recaptcha.key", "test-key",
        "--recaptcha.secret", "test-private", "--recaptcha.host", "https://www.google.com")
    with serving() as port:
        page = request(port, "GET", "/")
        assert b"test-key" in page and b"test-private" not in page
        request(port, "POST", "/api/login", body={"username": "admin", "password": PASSWORD}, status=403)
    cli("config", "set", "--recaptcha.key=", "--recaptcha.secret=")


def shared_upload():
    redis_port = free_port()
    with process(["redis-server", "--bind", "127.0.0.1", "--port", str(redis_port), "--save", "",
                  "--appendonly", "no", "--dir", str(temp)]) as proc:
        for _ in range(100):
            try:
                socket.create_connection(("127.0.0.1", redis_port), 1).close()
                break
            except OSError:
                assert proc.poll() is None
                time.sleep(0.05)
        args = ["--redisCacheUrl", f"redis://127.0.0.1:{redis_port}"]
        with serving(*args) as a, serving(*args) as b:
            token = login(a)
            url = request(a, "POST", "/api/tus/test.txt", token, status=201, **{"Upload-Length": "6"})["location"]
            for port, other, offset in ((a, b, 0), (b, a, 3)):
                assert request(other, "HEAD", url, token)["upload-offset"] == str(offset)
                request(port, "PATCH", url, token, b"abc", 204, **{"Upload-Offset": str(offset),
                        "Content-Type": "application/offset+octet-stream"})
            assert request(a, "GET", "/api/raw/test.txt", token) == b"abcabc"
            interrupted(client(a), client(b), token)
            assert paused(client(a), client(b), token) == {
                "held HEAD": 423, "held GET": 423,
                "held PATCH": 409, "held POST": 409, "held DELETE": 409,
                "other post": 201, "other patch": 204, "overflow": 413,
                "rollback": "3", "retry": 204, "retry content": b"oldfinal",
            }
            assert (root / "paused.bin").read_bytes() == b"oldfinal"
            request(b, "POST", "/api/logout", token, status=204)
            request(a, "GET", "/api/resources/", token, status=401)


def transports():
    cert, key = temp / "cert.pem", temp / "key.pem"
    subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=localhost", "-addext", "subjectAltName=DNS:localhost",
                    "-keyout", key, "-out", cert], check=True, stderr=subprocess.DEVNULL)
    with serving("--cert", cert, "--key", key) as port:
        conn = http.client.HTTPSConnection("localhost", port, context=ssl.create_default_context(cafile=str(cert)))
        conn.request("GET", "/health")
        assert conn.getresponse().status == 200
        conn.close()
    sock_path = temp / "server.sock"
    with serving("--socket", sock_path, "--socketPerm", "0600"), socket.socket(socket.AF_UNIX) as sock:
        assert sock_path.stat().st_mode & 0o777 == 0o600
        sock.settimeout(3)
        sock.connect(str(sock_path))
        sock.sendall(b"GET /health HTTP/1.1\r\nHost: localhost\r\n\r\n")
        assert b"200 OK" in sock.recv(1024)


def quick_setup():
    port = free_port()
    auto = temp / "quick-setup.json"
    config = temp / "quick-setup.yaml"
    config.write_text(f"database: {auto}\nroot: {root}\n")
    cmd = [BIN, "-c", config, "-a", "127.0.0.1", "--password", cli("hash", PASSWORD).strip()]
    with process(cmd, env={**os.environ, "FB_PORT": str(port), "FB_BASE_URL": "/drive"}) as proc:
        assert proc.stderr.readline().startswith("Listening on ")
        assert auto.exists()
        request(port, "POST", "/drive/api/login", body={"username": "admin", "password": PASSWORD})
        request(port, "GET", "/drive/health")
    legacy = temp / ".filebrowser.toml"
    legacy.write_text(f'database = "{auto}"\nroot = "{root}"\nport = {port}\n')
    with process([BIN, "--frontend", ROOT / "frontend/dist"], cwd=temp) as proc:
        assert proc.stderr.readline().startswith("Listening on ")
        login(port)
    missing = temp / "missing.json"
    result = subprocess.run([BIN, "-d", missing, "serve", "-r", root], capture_output=True, timeout=5)
    assert result.returncode and not missing.exists()


def large_upload():
    with serving() as port:
        token = login(port)
        interrupted(client(port), client(port), token)
        data = b"x" * (33 * 1024**2) + b"end"
        url = "/api/resources/large.bin"
        request(port, "POST", url, token, data)
        assert (root / "large.bin").stat().st_size == len(data)
        raw = "/api/raw/large.bin"
        request(port, "HEAD", raw, token, status=404)
        tag = request(port, "GET", raw, token, status=206, return_headers=True, Range="bytes=0-0")["etag"]
        request(port, "GET", raw, token, status=304, **{"If-None-Match": "W/" + tag})
        assert request(port, "GET", raw, token, status=206, Range="bytes=-3") == b"end"
        request(port, "PUT", url, token, iter([b"abc", b"def"]))
        assert request(port, "GET", raw, token) == b"abcdef"
        (root / "inside").symlink_to("large.bin")
        (root / "outside").symlink_to(temp / "unserved.txt")
        (temp / "unserved.txt").write_text("outside")
        assert request(port, "GET", "/api/raw/inside", token) == b"abcdef"
        request(port, "GET", "/api/raw/outside", token, status=403)
        request(port, "PUT", "/api/resources/inside", token, b"changed")
        assert (root / "inside").is_symlink() and (root / "large.bin").read_bytes() == b"changed"


def link_settings():
    cli("config", "set", "--followExternalSymlinks=true")
    with serving() as port:
        token = login(port)
        assert request(port, "GET", "/api/raw/outside", token) == b"outside"
    os.environ["FB_FOLLOW_EXTERNAL_SYMLINKS"] = "false"
    try:
        with serving() as port:
            request(port, "GET", "/api/raw/outside", login(port), status=403)
        with serving("--followExternalSymlinks") as port:
            assert request(port, "GET", "/api/raw/outside", login(port)) == b"outside"
    finally:
        del os.environ["FB_FOLLOW_EXTERNAL_SYMLINKS"]
    cli("config", "set", "--followExternalSymlinks=false")


def features():
    brand = temp / "brand"
    cache = temp / "cache"
    (brand / "img").mkdir(parents=True)
    (brand / "img/logo.svg").write_text("custom-logo")
    (brand / "custom.css").write_text("body{}")
    cli("config", "set", "--branding.files", brand, "--branding.name", "Demo")
    cli("cmds", "add", "after_upload", f"touch {temp}/hook-completed")
    cli("users", "update", "admin", "--perm.execute", "--commands", "echo")
    cli("rules", "add", "/hidden", "--username", "admin")
    assert json.loads(cli("rules", "ls", "-u", "admin"))[0]["path"] == "/hidden"
    cli("rules", "rm", "0", "-u", "admin")
    for group in ("config", "users"):
        for suffix in ("yaml", "json"):
            file = temp / f"{group}.{suffix}"
            cli(group, "export", file)
            cli(group, "import", file, *(["--overwrite"] if group == "users" else []))
    with serving("--enable-exec", "--cacheDir", cache, "--log", temp / "audit.log") as port:
        token = login(port)
        assert request(port, "GET", "/static/custom.css") == b"body{}"
        assert request(port, "GET", "/static/img/logo.svg") == b"custom-logo"
        assert b"Demo" in request(port, "GET", "/")
        image = (ROOT / "frontend/dist/img/icons/apple-touch-icon.png").read_bytes()
        request(port, "POST", "/api/resources/test.png", token, image)
        assert (temp / "hook-completed").exists()
        raw = request(port, "GET", "/api/preview/thumb/test.png", token)
        assert raw.startswith(b"\xff\xd8") and len(list(cache.glob("hy-preview-*"))) == 1
        assert request(port, "GET", "/api/preview/thumb/test.png", token) == raw
        (root / "test.ass").write_text("[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,Hello")
        assert b"00:00:01.000" in request(port, "GET", "/api/subtitle/test.ass", token)
        subprocess.run(["node", "-e", """
          const socket=new WebSocket('ws://127.0.0.1:'+process.env.PORT+'/api/command/',
            {headers:{'X-Auth':process.env.TEST_TOKEN}});
          socket.onopen=()=>socket.send('echo test');
          socket.onmessage=e=>process.exit(e.data==='test'?0:1);
          socket.onerror=()=>process.exit(1);
          setTimeout(()=>process.exit(2),5000);
        """], env={**os.environ, "PORT": str(port), "TEST_TOKEN": token}, check=True)
    assert "file.upload" in (temp / "audit.log").read_text()


if __name__ == "__main__":
    # Ignore host deployment settings while using disposable fixtures.
    for name in list(os.environ):
        if name.startswith("FB_"):
            del os.environ[name]
    os.chdir(ROOT)
    with tempfile.TemporaryDirectory() as tmp:
        temp = Path(tmp)
        db = temp / "database.json"
        root = temp / "files"
        root.mkdir()
        cli("config", "init", "--root", root)
        cli("users", "add", "admin", PASSWORD, "--perm.admin", "--scope", "/")
        for case in (quick_setup, authentication, shared_upload, transports, large_upload, link_settings, features):
            case()
            print(case.__name__, "passed", flush=True)
