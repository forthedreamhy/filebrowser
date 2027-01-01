"""Compare overlapping requests to local disposable servers, including a stalled TUS body."""
import json
import tempfile
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Barrier

from local_servers import isolated, login, pair, server
from upload_cases import patch, paused


def parallel(n, action):
    ready = Barrier(n, timeout=15)

    def run(i):
        ready.wait()
        return action(i)

    with ThreadPoolExecutor(n) as pool:
        return list(pool.map(run, range(n)))


def exercise(cmd, root):
    member = root / "member"
    (member / "sample.txt").write_bytes(b"0123456789")
    (member / "empty").write_bytes(b"")
    (member / "folder").mkdir()
    (root / "team/sample.txt").write_bytes(b"other scope")
    results = {}
    with server(cmd, root) as call:
        token = login(call)
        results.update(paused(call, call, token))
        url = "/api/tus/resume.bin"
        results["initial post"] = call("POST", url, token, **{"Upload-Length": "8"})[0]
        _, _, h = patch(call, token, url, 0, b"abc")
        results["patch headers"] = [h.get(k) for k in ("Upload-Offset", "Upload-Length", "Tus-Resumable")]
        results["duplicate post"] = call("POST", url, token, **{"Upload-Length": "10"})[0]
        for method in ("GET", "HEAD"):
            code, _, h = call(method, url, token)
            results[method + " partial"] = (code, h.get("Upload-Length"), h.get("Upload-Offset"),
                                            h.get("Cache-Control"), h.get("Tus-Resumable"))
        for offset in (-1, 2, 9, 2**63):
            results[f"offset {offset}"] = patch(call, token, url, offset, b"x")[0]
        results["cancel"] = call("DELETE", url, token)[0]
        for suffix in ("missing", "folder"):
            results["bad format " + suffix] = call("PATCH", "/api/tus/" + suffix, token, b"x")[0]
            results["invalid target " + suffix] = patch(call, token, "/api/tus/" + suffix, 0, b"x")[0]
        for name in ("part+1.txt", "new/child.txt", "blank", "x%2By", "x%2by", "a%26b",
                     "x%3Ay", "1%25", "%E4%B8%AD%E6%96%87", "q%3F", "a%20b"):
            target = "/api/tus/" + name
            code, _, h = call("POST", target, token, **{"Upload-Length": "1" if name != "blank" else "0"})
            results["location " + name] = (code, h.get("Location"))
            results["parent " + name] = (member / name).parent.is_dir()
            call("DELETE", target, token)

        retry = "/api/tus/retry.bin"
        for length in ("", "-1", "1.5", "9223372036854775808", "+4"):
            results["length " + length] = call("POST", retry, token, **{"Upload-Length": length})[0]
        for start, data in ((0, b""), ("+0", b"old"), (3, b"xx"), (1, b"x" * 1048576)):
            code, _, h = patch(call, token, retry, start, data)
            results[f"retry {start}"] = (code, h.get("Upload-Offset"))
        results["after rejects"] = call("HEAD", retry, token)[2].get("Upload-Offset")
        results["reset"] = call("POST", retry + "?override=true", token, **{"Upload-Length": "0"})[0]
        results["reset content"] = call("GET", "/api/raw/retry.bin", token)[:2]

        # Requests race at identical offsets. No participant can advance the same bytes twice.
        race = "/api/tus/race.bin"
        call("POST", race, token, **{"Upload-Length": "12"})
        rows = parallel(12, lambda i: patch(call, token, race, 0, bytes([i]) * 6)[0])
        results["same offset"] = dict(Counter(rows))
        results["single offset"] = call("HEAD", race, token)[2].get("Upload-Offset")
        results["complete"] = patch(call, token, race, 6, b"finish")[0]
        results["winning bytes"] = (member / "race.bin").read_bytes() == bytes([rows.index(204)]) * 6 + b"finish"
        results["complete head"] = call("HEAD", race, token)[0]

        def distinct(i):
            path = f"separate/{i}.bin"
            url = "/api/tus/" + path
            content = bytes([i]) * 65536
            codes = [call("POST", url, token, **{"Upload-Length": str(len(content))})[0]]
            for offset in range(0, len(content), 16384):
                codes.append(patch(call, token, url, offset, content[offset:offset + 16384])[0])
            return codes == [201, 204, 204, 204, 204] and (member / path).read_bytes() == content

        results["independent uploads"] = sum(parallel(12, distinct))
        # The Go direct POST path checks existence before opening. Only the Rust
        # implementation guarantees exclusive publication for competing requests.
        codes = parallel(12, lambda i: call("POST", "/api/resources/create.txt", token, bytes([i]) * 256)[0])
        winner = (member / "create.txt").read_bytes()
        assert codes.count(200) >= 1 and winner in [bytes([i]) * 256 for i in range(12) if codes[i] == 200]
        if root.parent.name == "rust":
            assert Counter(codes) == {200: 1, 409: 11}
        results["create intact"] = True

        for name in ("empty", "sample.txt"):
            for value in ("bytes=0-0", "bytes=0-", "bytes=-1", "bytes=2-1", "bytes=-0",
                          "bytes=0002-0003", "bytes= 2-3", "bytes=1-2,4-5", "bytes=0-999", "bytes=",
                          "bytes=-", "bytes=+1-+5", "bytes=4--1", "bytes=1-9223372036854775808",
                          "bytes=0-1,", "bytes=,0-1", "bytes=--0", "bytes=0--0", "foo=1-2,3-4"):
                code, data, h = call("GET", "/api/raw/" + name, token, Range=value)
                results[name + " " + value] = (code, h.get("Content-Range"), data if code < 400 else None)
        raw = "/api/raw/sample.txt"
        _, _, headers = call("GET", raw, token)
        tag = headers["ETag"]
        for label, condition in [
            ("strong", {"If-Range": tag}), ("weak", {"If-Range": "W/" + tag}),
            ("date", {"If-Range": headers["Last-Modified"]}),
            ("weak match", {"If-Match": "W/" + tag}),
            ("multiple", {"If-None-Match": '"other", ' + tag}),
            ("compound", {"If-Match": tag, "If-None-Match": tag}),
            ("unmodified", {"If-Unmodified-Since": "Sun, 06 Nov 1994 08:49:37 GMT"}),
        ]:
            code, data, h = call("GET", raw, token, Range="bytes=1-2", **condition)
            results["condition " + label] = (code, h.get("Content-Range"), data if code < 400 else None)
        code, data, _ = call("GET", "/api/usage/sample.txt", token)
        results["file usage"] = (code, json.loads(data))
        for name in ("folder", "sample.txt", "absent"):
            code, data, _ = call("GET", "/api/search/" + name, token)
            results["search " + name] = (code, data if code == 200 else None)
        directory = member / "catalog"
        directory.mkdir()
        for i in range(1024):
            (directory / f"note-{i:04}.txt").touch()
        searches = parallel(16, lambda _: call("GET", "/api/search/catalog/?query=note-000", token))
        results["parallel searches"] = dict(Counter(r[0] for r in searches))
        results["complete searches"] = sum(
            {json.loads(row)["path"] for row in data.splitlines() if row} ==
            {f"note-{i:04}.txt" for i in range(10)}
            for code, data, _ in searches if code == 200)
        repeated = "/api/tus/same-name.bin"
        starts = parallel(10, lambda _: call("POST", repeated, token, **{"Upload-Length": "4"})[0])
        results["single upload start"] = starts.count(201)
        if root.parent.name == "rust":
            assert Counter(starts) == {201: 1, 409: 9}
        results["start winner"] = patch(call, token, repeated, 0, b"done")[0]
        results["start bytes"] = (member / "same-name.bin").read_bytes()
        # Parallel renewals and a subsequent team switch must leave one valid context.
        sessions = parallel(10, lambda _: call("POST", "/api/renew", token))
        results["renew responses"] = dict(Counter(r[0] for r in sessions))
        latest = sessions[0][1].decode()
        results["renewed requests"] = sum(call("GET", "/api/raw/sample.txt", r[1].decode())[0] == 200
                                          for r in sessions)
        switched = parallel(8, lambda _: call("POST", "/api/teams/7/switch", latest))
        results["switch responses"] = dict(Counter(r[0] for r in switched))
        team = next(r[1].decode() for r in switched if r[0] == 200)
        results["old scope"] = call("GET", "/api/raw/sample.txt", latest)[0]
        results["new scope"] = call("GET", "/api/raw/sample.txt", team)[:2]
        call("POST", "/api/logout", team)
        results["after logout"] = call("GET", "/api/raw/sample.txt", team)[0]
    return results


if __name__ == "__main__":
    isolated()
    with tempfile.TemporaryDirectory() as tmp:
        go, rust = [exercise(cmd, root) for _, cmd, root in pair(Path(tmp))]
    for key, value in go.items():
        if value != rust.get(key):
            print(key, repr(value)[:120], repr(rust.get(key))[:120])
    assert go == rust, "Go/Rust concurrency or boundary mismatch"
    assert go["same offset"] == {204: 1, 409: 11} and go["winning bytes"]
    assert go["independent uploads"] == 12 and go["retry content"] == b"oldfinal"
    assert go["renewed requests"] == 10 and go["switch responses"] == {200: 1, 401: 7}
    assert go["complete searches"] == 16 and go["single upload start"] == 1
    assert go["old scope"] == go["after logout"] == 401
    print(f"Go and Rust agree on {len(go)} concurrency and boundary checks")
