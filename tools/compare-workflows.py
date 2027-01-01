"""Compare HTTP responses AND observable side effects on two independent sample trees."""
from legacy import legacy_dir
import gzip
import json
import shutil
import subprocess
import tarfile
import tempfile
import time
from email.parser import BytesParser
from email.policy import default
from email.utils import parsedate_to_datetime
from io import BytesIO
from pathlib import Path
from urllib.parse import quote, quote_plus
from zipfile import ZipFile

from local_servers import PASSWORD, ROOT, RUST, isolated, server


def unpack_ranges(body, content_type):
    if not content_type.startswith("multipart/"):
        return body[:32]
    message = BytesParser(policy=default).parsebytes(
        b"Content-Type: " + content_type.encode() + b"\r\n\r\n" + body)
    return [(p["Content-Range"], p.get_payload(decode=True)) for p in message.iter_parts()]


def workflow(command, root):
    result = {}
    for folder in ("member/set/sub", "member/other", "readonly", "team", "project", "second"):
        (root / folder).mkdir(parents=True)
    files = root / "member"
    for name, content in {
        "note.txt": b"0123456789", "unknown.demo": b"words", "binary": b"a\x00b",
        "readme": b"read", "test.json": b'{"k":1}', "empty.txt": b"", "empty.mp4": b"",
        "set/file2.txt": b"two", "set/file10.txt": b"ten", "set/sub/doc.txt": b"child",
        "set/hello +.txt": b"space", "set/sub/more.csv": b"a,b\n1,2\n",
        "other/note.txt": b"old", "other/clip.mp4": b"movie", "other/clip.zh.srt": b"srt"
    }.items():
        (files / name).write_bytes(content)
    (files / "set/sub").chmod(0o700)
    (files / "set/sub/doc.txt").chmod(0o600)
    (files / "other/clip.fake.srt").mkdir()
    (files / "other/Subs/clip.en").mkdir(parents=True)
    (files / "other/Subs/clip.en/movie.SRT").write_text("sample")
    (files / "other/Subs/one.vtt").write_text("WEBVTT")
    (files / "types").mkdir()
    for name, content in {
        "nul.txt": b"a\x00b", "demo.dat": b"hi", "manual.md": b"# heading", ".env": b"name=x",
        "end.demo": b"sentence\xe4\xb8", "note.csv": b"abc", "blob.bin": b"\x00\xff",
        "index.js": b"ok", "demo.pdf": b"%PDF", "song.ogg": b"x", "song.flac": b"x",
        "notes.yaml": b"v: 1", "voice.m4a": b"audio", "other.xyz": b"abc"
    }.items():
        (files / "types" / name).write_bytes(content)
    (files / "types/link.txt").symlink_to("../note.txt")
    (files / "types/link-dir").symlink_to("../set")
    (root / "team/shared.txt").write_text("team")
    (root / "team/table.csv").write_text("a,b")
    shutil.copyfile(ROOT / "frontend/dist/img/icons/apple-touch-icon.png", files / "other/pic.png")
    with server(command, root, "/drive") as call:
        def check(label, method, url, *args, **kwargs):
            assert label not in result
            status, data, headers = call(method, url, *args, **kwargs)
            result[label] = status
            return data, headers

        def login(name):
            status, raw, _ = call("POST", "/api/login", body={"username": name, "password": PASSWORD})
            assert status == 200, (name, status)
            return raw.decode()

        admin = login("admin")
        member = login("member")
        reader = call("POST", "/api/teams/7/switch", login("readonly"))[1].decode()
        _, headers = check("prefix", "GET", "")
        result["prefix location"] = headers.get("Location")
        for url in ("/files/", "/static/img/icons/apple-touch-icon.png", "/static/", "/api/users"):
            _, h = check(url, "GET", url, admin)
            result[url + " location"] = h.get("Location")
            result[url + " cache"] = h.get("Cache-Control")
        worker = next((ROOT / "frontend/dist/assets").glob("archive.worker-*.js"))
        for encoding in ("identity", "gzip"):
            data, h = check("script "+encoding, "GET", "/static/assets/" + worker.name,
                            **{"Accept-Encoding": encoding})
            result["script headers "+encoding] = [h.get(k) for k in (
                "Content-Type", "Content-Encoding", "Cache-Control", "Content-Security-Policy")]
            if h.get("Content-Encoding") == "gzip":
                data = gzip.decompress(data)
            assert data == worker.read_bytes()
        check("disabled signup", "POST", "/api/signup", body={})
        check("team missing", "POST", "/api/teams/33/switch", member)
        check("team zero", "DELETE", "/api/teams/0", admin)
        check("missing user", "GET", "/api/users/55", admin)
        check("missing share", "DELETE", "/api/share/", member)
        check("missing file", "GET", "/api/resources/nofile", member)
        check("renew by GET", "GET", "/api/renew", login("member"))
        for name in ["unknown.demo", "binary", "readme", "test.json", "empty.txt", "empty.mp4",
                     "other/clip.mp4", "other/pic.png", "set/", "other/"]:
            body, h = check("get " + name, "GET", "/api/resources/" + name, member)
            info = json.loads(body)
            result["metadata " + name] = {k: info.get(k) for k in (
                "name", "path", "extension", "type", "mode", "content", "subtitles", "resolution")}
            if "items" in info:
                result["listing " + name] = [(i["name"], i["type"], i.get("subtitles"),
                                               i.get("resolution")) for i in info["items"]]
        for entry in sorted((files / "types").iterdir()):
            route = "/api/resources/types/" + entry.name
            info = json.loads(check("type " + entry.name, "GET", route, member)[0])
            result["fields " + entry.name] = [info.get(k) for k in (
                "name", "extension", "mode", "type", "content", "isDir", "isSymlink")]
        for path in ("users", "users/2", "teams/mine", "teams", "settings"):
            payload = json.loads(check("profile " + path, "GET", "/api/" + path, admin)[0])
            if path == "users":
                result["account fields"] = [sorted(row) for row in payload]
            else:
                result["response " + path] = payload
        for method, path in (("GET","/api/unknown"),("GET","/api/users/invalid"),("GET","/api/teams/999"),
                             ("GET","/api/login"),("GET","/api/signup"),("HEAD","/api/raw/note.txt"),
                             ("POST","/api/raw/note.txt"), ("GET","/api/usage/"), ("GET","/api/usage/absent")):
            check(method+" "+path, method, path, member)
        data, _ = check("recursive", "GET", "/api/resources/recursive/set/", member)
        entries = json.loads(data)
        result["recursive fields"] = sorted(entries[0])
        result["recursive paths"] = [item["path"] for item in entries]
        check("recursive file", "GET", "/api/resources/recursive/note.txt", member)
        check("unknown checksum", "GET", "/api/resources/note.txt?checksum=crc", member)
        for name, user, preview in (("shared.txt", reader, ""), ("table.csv", reader, "csv"),
                                    ("note.txt", member, "metadata"), ("note.txt", member, "csv")):
            label = name + " encoding " + preview
            data, h = check(label, "GET", "/api/resources/" + name, user,
                            **{"X-Encoding": "true", "X-Preview": preview})
            result[label + " response"] = (json.loads(data).get("content"), json.loads(data).get("type")) \
                if data.startswith(b"{") else data
        for suffix in ("", "?inline=true"):
            data, h = check("raw" + suffix, "GET", "/api/raw/set/hello%20%2B.txt" + suffix, member)
            result["disposition" + suffix] = h.get("Content-Disposition")
            result["raw MIME" + suffix] = h.get("Content-Type")
            result["last modified" + suffix] = bool(h.get("Last-Modified"))
        for r in ("bytes=-30","bytes=1-3", "bytes=1-3,6-8", "bytes=2-99", "bytes=60-70", "bytes=-3", "garbage"):
            body, h = check(r, "GET", "/api/raw/note.txt", member, Range=r)
            result["range " + r] = (h.get("Content-Range"), unpack_ranges(body, h.get("Content-Type", ""))
                                    if result[r] < 400 else None)
        for field, value in [("If-Modified-Since", "Thu, 01 Jan 2099 00:00:00 GMT"),
                             ("If-Unmodified-Since", "Sat, 01 Jan 2000 00:00:00 GMT"),
                             ("If-Match", '"stale"'), ("If-None-Match", "*")]:
            check(field, "GET", "/api/raw/note.txt", member, **{field: value})
        for query in ("", "?files=file2.txt", "?files=sub", "?files=sub/doc.txt,sub/more.csv", "?files=file2.txt,file10.txt",
                      "?files=missing,file10.txt", "?algo=unknown"):
            body, h = check("archive" + query, "GET", "/api/raw/set/" + query, member)
            if result["archive" + query] == 200:
                with ZipFile(BytesIO(body)) as z:
                    result["zip" + query] = (h["Content-Disposition"], sorted((n, z.read(n)) for n in z.namelist()))
        for algo, mode in (("tar", "r:"), ("targz", "r:gz"), ("tarbz2", "r:bz2"), ("tarxz", "r:xz")):
            data, h = check(algo, "GET", "/api/raw/set/?algo="+algo, member)
            with tarfile.open(fileobj=BytesIO(data), mode=mode) as archive:
                result["tar " + algo] = (h["Content-Disposition"], sorted(
                    (f.name, archive.extractfile(f).read() if f.isfile() else None) for f in archive))
        for i, (src, action, dst, option) in enumerate([
            ("note.txt", "copy", "other/note.txt", "&rename=true"),
            ("note.txt", "copy", "note.txt", "&rename=true"),
            ("note.txt", "rename", "note.txt", ""),
            ("set", "copy", "set/nested", ""),
            ("set", "copy", "new/path/folder", ""),
            ("set", "copy", "other", "&override=true"),
            ("other", "copy", "other", "&rename=true"),
        ]):
            check("patch " + str(i), "PATCH", "/api/resources/" + src + "?action=" + action +
                  "&destination=" + quote("/" + dst, safe="") + option, member)
        result["copy tree"] = sorted((str(p.relative_to(files)), p.stat().st_mode & 0o777,
                                      p.read_bytes() if p.is_file() else None)
                                     for p in files.rglob("*"))
        for name, length in [("set", "2"), ("zero.txt", "0"), ("bad", "no"), ("space%20name", "3")]:
            _, h = check("upload " + name, "POST", "/api/tus/" + name, member, **{"Upload-Length": length})
            result["upload headers " + name] = [h.get(k) for k in ("Location", "Upload-Length", "Upload-Offset")]
        check("cancel", "DELETE", "/api/tus/space%20name", member)
        check("cancel twice", "DELETE", "/api/tus/space%20name", member)
        check("share missing path", "POST", "/api/share/gone", member, {})
        check("bad lifetime", "POST", "/api/share/set", member, {"expires": "abc"})
        check("typed lifetime", "POST", "/api/share/set", member, {"expires": 12})
        protected = {"password": "shared name+字", "expires": "3", "unit": "hours"}
        body, _ = check("share folder", "POST", "/api/share/set", member, protected)
        link = json.loads(body)["hash"]
        result["id length"] = len(link)
        hdr = {"X-Share-Password": quote_plus(protected["password"])}
        for sub in ("", "/sub", "/sub/doc.txt"):
            body, _ = check("public" + sub, "GET", "/api/public/share/" + link + sub, **hdr)
            if result["public" + sub] == 200:
                data = json.loads(body)
                result["public metadata" + sub] = (data["name"], data["path"], data.get("sorting"),
                                                    [i["name"] for i in data.get("items", [])],
                                                    len(data.get("token", "")))
        check("share note", "POST", "/api/share/note.txt", admin, {})  # absent at admin root
        check("admin share", "POST", "/api/share/member/set", admin, {})
        body, _ = check("share list", "GET", "/api/shares", admin)
        result["share order"] = [(row["userID"], row["expire"] != 0) for row in json.loads(body)]
        check("delete share", "DELETE", "/api/share/" + link, member)
        check("after delete", "GET", "/api/public/share/" + link, **hdr)
        team = {"name": "Project", "scope": "/project", "members": [{"userID": 3, "readOnly": False}]}
        body, _ = check("team add", "POST", "/api/teams", admin, team)
        team_id = json.loads(body)["id"]
        assert team_id == 9, team_id
        result["team id"] = team_id
        url = "/api/teams/" + str(team_id)
        check("team duplicate", "POST", "/api/teams", admin, dict(team, scope="/second"))
        check("team update", "PUT", url, admin, dict(team, id=team_id, name="Updated"))
        check("team remove", "DELETE", url, admin)
        check("team removed", "DELETE", url, admin)
        settings = json.loads(call("GET", "/api/settings", admin)[1])
        settings.update({"signup": True, "createUserDir": True, "userHomeBasePath": "/homes"})
        check("settings update", "PUT", "/api/settings", admin, settings)
        account = {"username": "someone", "password": PASSWORD}
        check("signup short password", "POST", "/api/signup", body=dict(account, password="ab"))
        check("signup", "POST", "/api/signup", body=account)
        check("repeated signup", "POST", "/api/signup", body=account)
        check("new login", "POST", "/api/login", body=account)
        users = json.loads(call("GET", "/api/users", admin)[1])
        result["user IDs"] = sorted((u["username"], u["id"]) for u in users)
        assert ("someone", 4) in result["user IDs"]
        result["home exists"] = (root / "homes/someone").is_dir()
        profile = {"username": "trial", "scope": "/trial", "password": PASSWORD, "perm": {"download": True}}
        create = {"what": "user", "data": profile, "current_password": PASSWORD}
        _, header = check("new account", "POST", "/api/users", admin, create)
        result["account location"] = header.get("Location")
        check("duplicate account", "POST", "/api/users", admin, create)
        body, _ = check("read account", "GET", "/api/users/5", admin)
        if result["read account"] == 200:
            result["created account"] = json.loads(body)
            assert not result["created account"].get("password")
        trial = login("trial")
        # Go compares the integer Unix seconds of issue and profile update.
        # Wait for the reference server clock to enter the next second before
        # changing preferences. The test process may use a different clock.
        def server_second():
            _, _, headers = call("GET", "/health")
            return parsedate_to_datetime(headers["Date"]).timestamp()

        start = server_second()
        for _ in range(40):
            time.sleep(0.1)
            if server_second() > start:
                break
        else:
            raise TimeoutError("server time did not advance")
        for key, value in [("locale", "fr"), ("viewMode", "mosaic"), ("sorting", {"by":"size","asc":True}),
                           ("singleClick", True), ("redirectAfterCopyMove", True), ("hideDotfiles", True),
                           ("dateFormat", True), ("aceEditorTheme", "chrome")]:
            check("update " + key, "PUT", "/api/users/5", admin, {
                "what": "user", "which": [key], "data": {"id": 5, key: value}})
        body, _ = check("read preferences", "GET", "/api/users/5", admin)
        if result["read preferences"] == 200:
            result["preferences"] = json.loads(body)
        _, h = check("session after preference change", "GET", "/api/resources/", trial)
        result["renew after update"] = h.get("X-Renew-Token")
        assert result["renew after update"] == "true", result["session after preference change"]
        token, _ = check("renew preferences", "POST", "/api/renew", trial)
        _, h = check("updated session", "GET", "/api/resources/", token.decode())
        result["renew after rotation"] = h.get("X-Renew-Token")
        assert result["renew after rotation"] is None
        check("delete account", "DELETE", "/api/users/5", admin, {"current_password": PASSWORD})
        check("deleted session", "GET", "/api/resources/", token.decode())
        check("remove root", "DELETE", "/api/users/1", admin, {"current_password": PASSWORD})
    return result


if __name__ == "__main__":
    isolated()
    with tempfile.TemporaryDirectory() as tmp:
        tmp = Path(tmp)
        old, new, go = tmp / "old.db", tmp / "new.json", tmp / "reference"
        subprocess.run(["go", "build", "-o", go, "."], cwd=legacy_dir(), check=True)
        subprocess.run(["go", "run", "tools/fixture.go", old, "workflow"], cwd=legacy_dir(), check=True)
        subprocess.run([RUST, "-d", new, "migrate", old], check=True)
        expected = workflow([go, "-d", old], tmp / "go" / "files")
        actual = workflow([RUST, "-d", new, "serve", "--frontend", ROOT / "frontend/dist"], tmp / "rust" / "files")
        diffs = [key for key in expected.keys() | actual.keys() if expected.get(key) != actual.get(key)]
        for key in sorted(diffs):
            print(key, repr(expected.get(key))[:500], repr(actual.get(key))[:500])
        assert not diffs, f"{len(diffs)} workflow differences"
        print(f"Go and Rust agree on {len(expected)} workflow checks")
