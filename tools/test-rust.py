"""Run after building Vue, with Go available to create a disposable source database."""
from contextlib import contextmanager
from http.client import HTTPConnection
from pathlib import Path
from subprocess import PIPE, Popen, run
from tempfile import TemporaryDirectory
from io import BytesIO
from zipfile import ZipFile
from legacy import legacy_dir
import hashlib
import json
import os

ROOT = Path(__file__).resolve().parents[1]
BINARY = ROOT / "target/release/filebrowser-hy"
PASSWORD = "Example-For-Fixture"


@contextmanager
def serving(database, root, *extra):
    with Popen([BINARY, "-d", database, "serve", "-r", root, "--listen", "127.0.0.1:0", *extra],
               stderr=PIPE, text=True) as server:
        try:
            line = server.stderr.readline().strip()
            assert line.startswith("Listening on "), line
            yield int(line.rsplit(":", 1)[1])
        finally:
            server.terminate()
            server.wait(timeout=10)


def http(method, path, token="", body=None, status=200, **headers):
    if token:
        headers["X-Auth"] = token
    if isinstance(body, dict):
        body = json.dumps(body).encode()
        headers["Content-Type"] = "application/json"
    conn = HTTPConnection("127.0.0.1", port, timeout=15)
    try:
        conn.request(method, path, body, headers)
        res = conn.getresponse()
        raw = res.read()
        assert res.status == status, (method, path, res.status, status)
        if res.getheader("content-type", "").startswith("application/json"):
            return json.loads(raw)
        if res.status == 201 or method == "HEAD":
            return res.headers
        return raw
    finally:
        conn.close()


def login(name, password=PASSWORD):
    return http("POST", "/api/login", body={"username": name, "password": password}).decode()


def exercise(root):
    assert http("GET", "/health") == {"status": "OK"}
    page = http("GET", "/files/")
    assert b"[{[" not in page and b"/static/assets/" in page
    http("GET", "/api/resources/", status=401)
    http("POST", "/api/login", body={"username": "member", "password": "wrong"}, status=403)
    admin = login("admin")
    member = login("member")
    users = http("GET", "/api/users", admin)
    assert len(users) == 3 and all(u["password"] == "" for u in users)
    assert "key" not in http("GET", "/api/settings", admin)
    assert http("GET", "/api/teams/mine", member) == [{"id": 7, "name": "Team", "readOnly": False}]
    assert http("GET", "/api/resources/note.txt", member)["content"] == "memo"
    http("GET", "/api/users", member, status=403)
    http("GET", "/api/resources/hidden", member, status=403)
    http("GET", "/api/raw/private", member, status=403)

    assert http("GET", "/api/public/dl/legacy") == b"memo"
    http("GET", "/api/public/share/expired", status=404)
    http("GET", "/api/public/share/old", status=401)
    old = http("GET", "/api/public/share/old", **{"X-Share-Password": PASSWORD})
    assert old["token"] == "fixture-token"
    assert http("GET", "/api/public/dl/old?token=fixture-token") == b"shared"
    links = http("GET", "/api/shares", admin)
    assert len(links) == 2 and all("token" not in s and "password_hash" not in s for s in links)

    reader = http("POST", "/api/teams/7/switch", login("readonly")).decode()
    assert http("GET", "/api/raw/shared.txt", reader, Range="bytes=1-3", status=206) == b"har"
    http("POST", "/api/resources/no", reader, b"test", 403)
    http("POST", "/api/share/shared.txt", reader, {}, 403)
    team = http("POST", "/api/teams/7/switch", member).decode()
    http("GET", "/api/resources/", member, status=401)
    assert [e["name"] for e in http("GET", "/api/resources/", team)["items"]] == ["shared.txt"]
    http("POST", "/api/resources/docs/", team)
    http("POST", "/api/resources/docs/test.txt", team, b"draft")
    http("POST", "/api/resources/docs/test.txt", team, b"conflict", 409)
    http("PUT", "/api/resources/docs/test.txt", team, b"edited")
    http("PATCH", "/api/resources/docs/test.txt?action=copy&destination=%2Fcopy.txt", team)
    http("PATCH", "/api/resources/copy.txt?action=rename&destination=%2Fnew.txt", team)
    assert json.loads(http("GET", "/api/search/?query=new", team))["path"] == "new.txt"
    entries = http("GET", "/api/resources/recursive/", team)
    assert len(entries) == 4
    assert http("GET", "/api/resources/new.txt?checksum=sha256", team)["checksums"]["sha256"] == hashlib.sha256(b"edited").hexdigest()
    assert ZipFile(BytesIO(http("GET", "/api/raw/docs/?algo=zip", team))).read("test.txt") == b"edited"
    for fmt in ["tar", "targz", "tarbz2", "tarxz", "tarlz4", "tarsz", "tarbr", "tarzst"]:
        assert http("GET", "/api/raw/docs/?algo=" + fmt, team)

    upload = http("POST", "/api/tus/new.txt?override=true", team, status=201, **{"Upload-Length": 6})["location"]
    http("PATCH", upload, team, b"abc", 204, **{"Content-Type":"application/offset+octet-stream","Upload-Offset": 0})
    assert http("HEAD", upload, team)["upload-offset"] == "3"
    assert (root / "team/new.txt").read_bytes() == b"edited"
    http("PATCH", upload, team, b"def", 409, **{"Content-Type":"application/offset+octet-stream","Upload-Offset": 0})
    http("PATCH", upload, team, b"def", 204, **{"Content-Type":"application/offset+octet-stream","Upload-Offset": 3})
    assert http("GET", "/api/raw/new.txt", Cookie="auth=" + team) == b"abcdef"
    cancelled = http("POST", "/api/tus/unfinished", team, status=201, **{"Upload-Length": 9})["location"]
    http("DELETE", cancelled, team, status=204)
    assert not (root / "team/unfinished").exists()
    link = http("POST", "/api/share/docs", team, {"expires": "1", "unit": "hours"})["hash"]
    assert http("GET", f"/api/public/dl/{link}/test.txt") == b"edited"
    http("DELETE", "/api/share/" + link, team)
    http("GET", f"/api/public/share/{link}", status=404)
    http("DELETE", "/api/resources/docs", team,status=204)
    http("POST", "/api/users/2/revoke", admin,status=204)
    http("GET", "/api/resources/", team, status=401)
    http("POST", "/api/logout", admin,status=204)
    http("GET", "/api/users", admin, status=401)


def new_install(admin_password, root):
    admin = login("admin", admin_password)
    settings = http("GET", "/api/settings", admin)
    settings["teamIsolation"] = True
    http("PUT", "/api/settings", admin, settings)
    new_user = dict(settings["defaults"], username="staff", password=PASSWORD, scope="/home/staff")
    http("POST", "/api/users", admin, {"what": "user", "data": new_user, "current_password": admin_password}, 201)
    staff = login("staff")
    assert (root / "home/staff").is_dir()
    team = {"id": 0, "name": "Test", "scope": "/team", "members": [{"userID": 2, "readOnly": True}]}
    saved = http("POST", "/api/teams", admin, team)
    assert saved["id"] == 1
    http("GET", "/api/teams/mine", staff, status=401)
    staff = login("staff")
    assert http("GET", "/api/teams/mine", staff)[0]["readOnly"]
    http("PUT", "/api/users/2", staff, {"what": "user", "which": ["password"], "current_password": PASSWORD,
                                        "data": {"id": 2, "password": PASSWORD + "2"}})
    http("GET", "/api/resources/", staff, status=401)
    staff = login("staff", PASSWORD + "2")
    http("POST", "/api/resources/clip.mp4", staff, b"")
    http("POST", "/api/resources/clip.srt", staff, b"1\n00:00:01,001 --> 00:00:02,222\nhello")
    assert http("GET", "/api/resources/clip.mp4", staff)["subtitles"] == ["/clip.srt"]
    assert b"00:00:01.001" in http("GET", "/api/subtitle/clip.srt", staff)
    http("POST", "/api/resources/picture.png", staff, (ROOT / "frontend/dist/img/icons/apple-touch-icon.png").read_bytes())
    assert http("GET", "/api/preview/thumb/picture.png", staff).startswith(b"\xff\xd8")
    http("DELETE", "/api/teams/1", admin, status=204)
    http("DELETE", "/api/users/2", admin, {"current_password": admin_password})
    assert len(http("GET", "/api/users", admin)) == 1


if __name__ == "__main__":
    # Ignore host deployment settings while using disposable fixtures.
    for name in list(os.environ):
        if name.startswith("FB_"):
            del os.environ[name]
    os.chdir(ROOT)
    run(["cargo", "build", "--locked", "--release"], check=True)
    with TemporaryDirectory() as tmp:
        base = Path(tmp)
        root = base / "data"
        for name in ["member", "team", "readonly"]:
            (root / name).mkdir(parents=True)
        (root / "member/note.txt").write_text("memo")
        (root / "team/shared.txt").write_text("shared")
        old, db = base / "filebrowser.db", base / "rust.json"
        run(["go", "run", "tools/fixture.go", old], cwd=legacy_dir(), check=True)
        before = old.read_bytes()
        migrate = [BINARY, "-d", db, "migrate", old]
        run(migrate, check=True)
        assert old.read_bytes() == before
        assert run(migrate, stderr=PIPE).returncode != 0
        assert db.stat().st_mode & 0o077 == 0
        with serving(db, root) as port:
            exercise(root)
        with serving(db, root) as port:
            assert http("GET", "/api/public/dl/legacy") == b"memo"
            assert len(http("GET", "/api/teams", login("admin"))) == 1
        assert old.read_bytes() == before
        fresh = base / "new.json"
        result = run([BINARY, "-d", fresh, "init"], stdout=PIPE, text=True, check=True)
        with serving(fresh, root) as port:
            new_install(result.stdout.strip().split()[-1], root)
        with serving(db, root, "--base-url", "/drive") as port:
            assert b"/drive/static/" in http("GET", "/drive/files/")
            assert http("GET", "/drive/api/public/dl/legacy") == b"memo"
        print("Migration and Rust API tests passed")
