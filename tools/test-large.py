"""Stream bounded-memory direct and TUS transfers into two isolated file trees."""
import argparse
import hashlib
import json
import shutil
import tempfile
import time
from http.client import HTTPConnection
from pathlib import Path

from local_servers import isolated, login, pair, server
from soak import resources
from upload_cases import CHUNK

MIB = 1 << 20
PATTERN = bytes(range(256)) * (MIB // 256)


def blocks(start, end):
    # Embed the block number so duplicated or reordered chunks change the hash.
    while start < end:
        index, offset = divmod(start, MIB)
        n = min(MIB - offset, end - start)
        block = index.to_bytes(8, "little") + PATTERN[8:]
        yield block[offset:offset+n]
        start += n


def transfer(call, token, member, size, chunk):
    method = "tus" if chunk else "direct"
    path = f"/api/tus/{method}" if chunk else f"/api/resources/{method}"
    raw = f"/api/raw/{method}"
    expected = hashlib.sha256()

    def send(start, end):
        for data in blocks(start, end):
            expected.update(data)
            yield data

    def connection():
        return HTTPConnection("127.0.0.1", call.port, timeout=180, blocksize=MIB)

    started = time.monotonic()
    if chunk:
        assert call("POST", path, token, **{"Upload-Length": str(size)})[0] == 201
    for offset in range(0, size, chunk or size):
        end = min(offset + (chunk or size), size)
        conn = connection()
        try:
            headers = {"X-Auth": token, "Content-Length": str(end-offset)}
            if chunk:
                headers.update(CHUNK, **{"Upload-Offset": str(offset)})
            conn.request("PATCH" if chunk else "POST", path, send(offset, end), headers)
            response = conn.getresponse()
            response.read()
            assert response.status == (204 if chunk else 200), (method, offset, response.status)
            if chunk:
                assert response.headers["Upload-Offset"] == str(end)
        finally:
            conn.close()
        if chunk and end < size:
            code, _, h = call("HEAD", path, token)
            assert code == 200 and h["Upload-Offset"] == str(end) and h["Upload-Length"] == str(size)
    uploaded = time.monotonic()
    if chunk:
        assert call("HEAD", path, token)[0] == 404
    assert (member / method).stat().st_size == size
    # Read through the 2 GiB boundary in the full run, then verify a
    # disconnected full download resumed by a conditional byte range.
    start = size - 123 - 64
    code, data, h = call("GET", raw, token, Range=f"bytes={start}-")
    assert code == 206 and data == b"".join(blocks(start, size))
    assert h["Content-Range"] == f"bytes {start}-{size-1}/{size}"
    digest = hashlib.sha256()
    resume = size // 3 + 17
    download_start = time.monotonic()
    for offset, end in [(0, resume), (resume, size)]:
        conn = connection()
        try:
            headers = {"X-Auth": token}
            if offset:
                headers.update({"If-Range": h["ETag"], "Range": f"bytes={offset}-"})
            conn.request("GET", raw, headers=headers)
            response = conn.getresponse()
            assert response.status == (206 if offset else 200)
            assert int(response.headers["Content-Length"]) == size - offset
            if offset:
                assert response.headers["Content-Range"] == f"bytes {offset}-{size-1}/{size}"
            remaining = end-offset
            while remaining:
                data = response.read(min(remaining, MIB))
                assert data, (method, remaining)
                digest.update(data)
                remaining -= len(data)
            response.close()
        finally:
            conn.close()
    downloaded = time.monotonic()
    assert digest.digest() == expected.digest()
    with (member / method).open("rb") as f:
        assert hashlib.file_digest(f, "sha256").digest() == expected.digest()
    return {"bytes": size, "sha256": digest.hexdigest(), "chunk": chunk,
            "upload_s": round(uploaded-started, 3), "download_s": round(downloaded-download_start, 3),
            "peak_rss_kib": resources(call.pid)["peak_rss_kib"]}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--mib", type=int, default=16, help="MiB plus 123 bytes, per file")
    parser.add_argument("--report", type=Path)
    args = parser.parse_args()
    if not 1 <= args.mib <= 16384:
        parser.error("choose 1..16384 MiB")
    isolated()
    results = {}
    with tempfile.TemporaryDirectory() as tmp:
        size = args.mib*MIB + 123
        if shutil.disk_usage(tmp).free < 6*size + (512 << 20):
            parser.error("not enough temporary storage")
        for engine, cmd, root in pair(Path(tmp)):
            with server(cmd, root) as call:
                token = login(call)
                results[engine] = {}
                for kind, chunk in (("direct", 0), ("tus", min(32, max(1, args.mib//4))*MIB)):
                    row = transfer(call, token, root / "member", size, chunk)
                    results[engine][kind] = row
                    print(engine, kind, row, flush=True)
        assert len({r["sha256"] for result in results.values() for r in result.values()}) == 1
    if args.report:
        with args.report.open("x") as stream:
            json.dump(results, stream, indent=2)
            stream.write("\n")
