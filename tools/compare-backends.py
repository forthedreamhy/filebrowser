"""Exercise matching API contracts against two separate copies of a Go fixture."""
from legacy import legacy_dir
import base64
import json
import os
import shutil
import socket
import subprocess
import tempfile
import time
from http.client import HTTPConnection
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RUST = ROOT / "target/release/filebrowser-hy"


def exercise(command, directory):
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = s.getsockname()[1]
    result = {}
    def request(method, path, token="", data=None, **headers):
        if isinstance(data, dict):
            data = json.dumps(data)
            headers["Content-Type"] = "application/json"
        if token:
            headers["X-Auth"] = token
        conn = HTTPConnection("127.0.0.1", port, timeout=10)
        try:
            conn.request(method, path, data, headers)
            resp = conn.getresponse()
            raw = resp.read()
            key = f"{len(result)+1} {method} {path}"
            result[key] = resp.status
            if resp.status >= 400:
                return None
            if method == "HEAD":
                result[key] = (resp.status, resp.getheader("upload-offset"), resp.getheader("upload-length"))
            if resp.status == 201:
                return resp.getheader("location")
            if raw.count(b".") == 2 and path.startswith(("/api/login", "/api/renew", "/api/teams/")) and not raw.startswith(b"["):
                user = json.loads(base64.urlsafe_b64decode(raw.split(b".")[1] + b"==="))["user"]
                result[key] = (resp.status, user["id"], user["perm"], user.get("teamID"))
                return raw.decode()
            if path.startswith("/api/preview/"):
                result[key] = (resp.status, resp.getheader("content-type"), raw[:2].hex(), bool(resp.getheader("etag")))
            elif path.startswith("/api/subtitle/"):
                result[key] = (resp.status, resp.getheader("content-type"), raw.decode().strip(), bool(resp.getheader("etag")))
            elif path.startswith("/api/search/"):
                result[key] = (resp.status, sorted((row["dir"], row["path"]) for row in
                               (json.loads(x) for x in raw.splitlines() if x.strip())))
            elif raw.startswith((b"{", b"[")):
                value = json.loads(raw)
                if isinstance(value, dict):
                    if "items" in value:
                        value = [(x["name"], x["type"], x["isDir"]) for x in value["items"]]
                    elif "name" in value:
                        value = (value.get("name"), value.get("type"), value.get("content"),value.get("checksums"))
                    elif path == "/api/settings":
                        value = sorted(value)
                    else:
                        value = sorted(value.keys())
                elif path == "/api/users":
                    value = [(x["username"], x["scope"], x["perm"]) for x in value]
                elif path == "/api/shares":
                    value = sorted(x["hash"] for x in value)
                elif path.startswith("/api/resources/recursive"):
                    value = sorted(x["path"] for x in value)
                result[key] = (resp.status, value)
            elif raw:
                result[key] = (resp.status, raw.decode())
        finally:
            conn.close()

    def login(name, password="Example-For-Fixture"):
        return request("POST", "/api/login", data={"username": name, "password": password})

    with subprocess.Popen([*command, "-r", directory, "-a", "127.0.0.1", "-p", str(port)],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            for _ in range(100):
                try:
                    request("GET", "/health")
                    break
                except ConnectionRefusedError:
                    assert proc.poll() is None, "server exited"
                    time.sleep(0.1)
            request("GET", "/api/resources/")
            login("admin", "wrong")
            admin = login("admin")
            member = login("member")
            assert admin and member
            for path in ("users", "settings", "teams", "shares", "users/1", "resources/"):
                request("GET", "/api/" + path, admin)
            for path in ("teams/mine", "users", "resources/", "resources/note.txt",
                         "resources/note.txt?checksum=sha256", "raw/note.txt", "resources/hidden", "resources/private"):
                request("GET", "/api/" + path, member)
            request("GET", "/api/raw/note.txt", member, Range="bytes=1-2")
            for path in ("preview/thumb/picture.png", "preview/big/picture.png", "preview/thumb/note.txt",
                         "preview/thumb/picture.png?inline=true", "preview/big/picture.png?inline=true",
                         "subtitle/movie.srt", "subtitle/movie.vtt", "subtitle/note.txt"):
                request("GET", "/api/" + path, member)
            request("GET", "/api/subtitle/movie.vtt", member, Range="bytes=0-5")
            request("GET", "/api/preview/thumb/picture.png?inline=true", member, Range="bytes=0-1")
            for path in ("preview/thumb/picture.png", "raw/note.txt", "subtitle/movie.srt"):
                request("GET", "/api/" + path, member, **{"If-None-Match": "*"})
            request("GET", "/api/public/share/old")
            request("GET", "/api/public/share/old", **{"X-Share-Password": "Example-For-Fixture"})
            request("GET", "/api/public/dl/old?token=fixture-token")
            request("GET", "/api/public/dl/legacy")
            request("GET", "/api/public/share/expired")
            reader = request("POST", "/api/teams/7/switch", login("readonly"))
            request("POST", "/api/resources/blocked", reader, "text")
            team = request("POST", "/api/teams/7/switch", member)
            request("GET", "/api/resources/", member)
            request("GET", "/api/resources/", team)
            team = request("POST", "/api/renew", team)
            request("POST", "/api/resources/docs/", team)
            request("POST", "/api/resources/docs/note.txt", team, "hello")
            request("POST", "/api/resources/docs/note.txt", team, "hello")
            request("PUT", "/api/resources/docs/note.txt", team, "hello again")
            request("PATCH", "/api/resources/docs/note.txt?action=copy&destination=%2Fcopy.txt", team)
            request("PATCH", "/api/resources/copy.txt?action=rename&destination=%2Frename.txt", team)
            request("GET", "/api/resources/recursive/", team)
            request("GET", "/api/raw/rename.txt", team)
            for term in ("note", "NOTE", "case:sensitive%20NOTE", "type:txt", "docs", "type:music", "%22note.txt%22"):
                request("GET", "/api/search/?query=" + term, team)
            request("GET", "/api/search/docs/?query=note", team)
            request("DELETE", "/api/resources/docs", team)
            target = request("POST", "/api/tus/new.txt", team, **{"Upload-Length": "6"})
            result["tus location"] = target
            for offset in (0, 3):
                request("PATCH", target, team, b"abc", **{"Upload-Offset": str(offset), "Content-Type": "application/offset+octet-stream"})
                request("HEAD", target, team)
            request("GET", "/api/raw/new.txt", team)
            request("PUT", "/api/users/3", admin, {"which": ["locale"], "data": {"id": 3, "locale": "en"}})
            for field, val, pwd in (("locale", "en", ""), ("username", "new-reader", "incorrect"),
                                    ("lockPassword", True, "Example-For-Fixture"),
                                    ("username", "reader", "Example-For-Fixture")):
                request("PUT", "/api/users/3", admin, {"what": "user", "which": [field], "current_password": pwd,
                                                        "data": {"id": 3, field: val}})
            request("GET", "/api/users", admin)
            login("reader")
            request("POST", "/api/users/2/revoke", admin)
            request("GET", "/api/resources/", team)
            request("POST", "/api/logout", admin)
            request("GET", "/api/users", admin)
        finally:
            proc.terminate()
            proc.wait(timeout=10)
    return result


if __name__ == "__main__":
    # Ignore host deployment settings while using disposable fixtures.
    for name in list(os.environ):
        if name.startswith("FB_"):
            del os.environ[name]
    os.chdir(ROOT)
    with tempfile.TemporaryDirectory() as folder:
        tmp = Path(folder)
        old, new = tmp / "filebrowser.db", tmp / "state.json"
        go = tmp / "reference"
        subprocess.run(["go", "build", "-o", go, "."], cwd=legacy_dir(), check=True)
        subprocess.run(["go", "run", "tools/fixture.go", old], cwd=legacy_dir(), check=True)
        subprocess.run([RUST, "-d", new, "migrate", old], check=True)
        for user in ("member", "readonly", "team"):
            (tmp / "original" / user).mkdir(parents=True)
        (tmp / "original/member/note.txt").write_text("memo")
        shutil.copyfile(ROOT / "frontend/dist/img/icons/apple-touch-icon.png", tmp / "original/member/picture.png")
        (tmp / "original/member/movie.srt").write_text("1\n00:00:01,001 --> 00:00:02,222\nhello<br>world\n")
        (tmp / "original/member/movie.vtt").write_text("WEBVTT\n\n00:00:01.001 --> 00:00:02.222\nhello\n")
        (tmp / "original/team/shared.txt").write_text("shared")
        for name in ("File2.txt", "file10.txt", "Z.txt"):
            (tmp / "original/team" / name).write_text(name)
        shutil.copytree(tmp / "original", tmp / "rust")
        reference = exercise([go, "-d", old], tmp / "original")
        actual = exercise([RUST, "-d", new, "serve"], tmp / "rust")
        diffs = [k for k in reference.keys() | actual.keys() if reference.get(k) != actual.get(k)]
        for key in sorted(diffs):
            print(key, reference.get(key), actual.get(key))
        assert not diffs, f"{len(diffs)} differences"
        print(f"Go and Rust agree on {len(reference)} API checks")
