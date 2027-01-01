"""Run a timed, fixed-concurrency read/write workload against disposable local fixtures."""
import argparse
import json
import math
import tempfile
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from threading import Barrier, Event

from local_servers import isolated, login, pair, server
from upload_cases import patch, pending


def resources(pid):
    base = Path(f"/proc/{pid}")
    fields = {"VmRSS:": "rss_kib", "VmHWM:": "peak_rss_kib", "Threads:": "threads"}
    row = {fields[k]: int(v[0]) for k, *v in map(str.split, (base / "status").read_text().splitlines())
           if k in fields}
    row["fds"] = len(list((base / "fd").iterdir()))
    return row


def exercise(cmd, root, seconds, clients):
    member = root / "member"
    folder = member / "catalog"
    folder.mkdir()
    names = {f"part-{i:03}.txt" for i in range(128)}
    for name in names:
        (folder / name).write_bytes(b"note")
    binary = bytes(range(251)) * 8192
    (member / "binary").write_bytes(binary)
    with server(cmd, root) as call:
        token = login(call)
        for path in ("/api/tus/idle", "/api/tus/slow"):
            assert call("POST", path, token, **{"Upload-Length": "8"})[0] == 201
            assert patch(call, token, path, 0, b"old")[0] == 204
        stop = Event()
        ready = Barrier(clients + 1, timeout=30)
        before = resources(call.pid)
        counts = Counter()
        latency = Counter()
        samples = []
        # Each worker owns its output file. The checks cover concurrent traffic,
        # including read-after-write, without relying on scheduling order.
        def worker(n):
            iteration = n
            requests = Counter()
            histogram = Counter()
            written = None
            ready.wait()
            try:
                while not stop.is_set():
                    start = time.monotonic()
                    op = iteration % 16
                    if op == 0:
                        name = "write"
                        written = (n.to_bytes(2, "little") + iteration.to_bytes(6, "little")) * 4096
                        status, _, _ = call("POST", f"/api/resources/worker-{n}?override=true", token, written)
                        assert status == 200, (name, status)
                    elif op == 1 and written is not None:
                        name = "verify"
                        status, data, _ = call("GET", f"/api/raw/worker-{n}", token)
                        assert status == 200 and data == written, (name, status)
                    elif op in (2, 3):
                        name = "search"
                        status, data, _ = call("GET", "/api/search/catalog/?query=part-00", token)
                        rows = sorted(json.loads(line)["path"] for line in data.splitlines() if line)
                        assert status == 200 and rows == [f"part-{j:03}.txt" for j in range(10)], (name, status)
                    elif op in (4, 5):
                        name = "listing"
                        status, data, _ = call("GET", "/api/resources/catalog/", token)
                        items = json.loads(data)["items"]
                        assert status == 200 and len(items) == len(names) and {x["name"] for x in items} == names
                    else:
                        name = "range"
                        pos = (iteration * 997) % (len(binary) - 65536)
                        status, data, _ = call("GET", "/api/raw/binary", token, Range=f"bytes={pos}-{pos+65535}")
                        assert status == 206 and data == binary[pos:pos+65536], (name, status)
                    histogram[math.ceil((time.monotonic() - start) * 1000)] += 1
                    requests[name] += 1
                    iteration += 1
            except BaseException:
                stop.set()
                raise
            return requests, histogram

        with pending(call, token, "/api/tus/slow") as slow, ThreadPoolExecutor(clients) as pool:
            tasks = [pool.submit(worker, i) for i in range(clients)]
            start = time.monotonic()
            ready.wait()
            try:
                while (left := start + seconds - time.monotonic()) > 0:
                    if stop.wait(min(30, left)):
                        break
                    row = dict(second=round(time.monotonic()-start, 2), **resources(call.pid))
                    print(root.parent.name, row, flush=True)
                    samples.append(row)
            finally:
                stop.set()
            for task in tasks:
                batch, timings = task.result()
                counts.update(batch)
                latency.update(timings)
            elapsed = time.monotonic() - start
            slow.send(b"5\r\nfinal\r\n0\r\n\r\n")
            response = slow.getresponse()
            assert response.status == 204, response.status
            response.read()
        assert (member / "slow").read_bytes() == b"oldfinal"
        idle = call("HEAD", "/api/tus/idle", token)[0]
        if seconds >= 190:
            assert idle == 404, idle
        assert call("GET", "/health")[0] == 200
        total = sum(counts.values())
        assert total >= clients and len(counts) == 5, counts
        percentiles = {}
        cumulative = 0
        for ms, count in sorted(latency.items()):
            cumulative += count
            for pct in (50, 95, 99, 100):
                if cumulative * 100 >= total * pct:
                    percentiles.setdefault(f"p{pct}_ms", ms)
        return dict(clients=clients, elapsed_s=round(elapsed, 3), requests=total, by_operation=counts,
                    rps=round(total/elapsed, 1), **percentiles, before=before, samples=samples,
                    after=resources(call.pid), idle_status=idle, slow_upload_verified=True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--engine", choices=("go", "rust", "both"), default="both")
    parser.add_argument("--seconds", type=int, default=300)
    parser.add_argument("--clients", type=int, default=64)
    parser.add_argument("--report", type=Path)
    args = parser.parse_args()
    if not (2 <= args.seconds <= 86400 and 1 <= args.clients <= 256):
        parser.error("use 2..86400 seconds and 1..256 clients")
    isolated()
    results = {}
    with tempfile.TemporaryDirectory() as tmp:
        for engine, cmd, root in pair(Path(tmp)):
            if args.engine in ("both", engine):
                results[engine] = exercise(cmd, root, args.seconds, args.clients)
                print(engine, results[engine], flush=True)
    if args.report:
        with args.report.open("x") as stream:
            json.dump(results, stream, indent=2)
            stream.write("\n")
