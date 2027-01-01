"""Bounded local benchmark. No external endpoint or deployment database is accepted."""
import argparse
import json
import math
import platform
import shutil
import subprocess
import tempfile
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from statistics import median
from threading import Barrier

from local_servers import ROOT, RUST, isolated, login, pair, server


def run_phase(clients, count, job):
    # Exclude pool startup and warm-up from the interval. Each worker has
    # one outstanding request. Latency includes reading the complete body.
    job(-1)
    start = 0.0

    def start_phase():
        nonlocal start
        start = time.perf_counter()

    ready = Barrier(clients + 1, action=start_phase, timeout=30)

    def worker(n):
        timings = []
        ready.wait()
        for i in range(n, count, clients):
            start = time.perf_counter()
            transferred = job(i)
            timings.append(((time.perf_counter() - start) * 1000, transferred))
        return timings

    with ThreadPoolExecutor(clients) as pool:
        work = [pool.submit(worker, n) for n in range(clients)]
        ready.wait()
        rows = [row for f in work for row in f.result()]
        elapsed = time.perf_counter() - start
    samples = sorted(t for t, _ in rows)
    assert len(samples) == count
    return {"requests": count, "clients": clients, "seconds": round(elapsed, 4),
            "rps": round(count / elapsed, 2),
            "p50_ms": round(samples[math.ceil(count * .50) - 1], 3),
            "p95_ms": round(samples[math.ceil(count * .95) - 1], 3),
            "p99_ms": round(samples[math.ceil(count * .99) - 1], 3),
            "max_ms": round(samples[-1], 3),
            "payload_mib_s": round(sum(b for _, b in rows) / elapsed / 2**20, 2)}


def benchmark(cmd, root, full):
    member = root / "member"
    size, clients, jobs = (2048, 16, 1024) if full else (256, 4, 64)
    directory = member / "many"
    directory.mkdir()
    for i in range(size):
        (directory / f"item-{i:05}.txt").write_text("small text")
    binary = bytes(range(256)) * 8192
    (member / "download.bin").write_bytes(binary)
    (member / "document.txt").write_bytes(b"hello")
    (member / "out").mkdir()
    with server(cmd, root) as call:
        token = login(call)
        results = {}

        def request(method, path, body=None, **headers):
            code, data, _ = call(method, "/api/" + path, token, body, **headers)
            assert code == (206 if "Range" in headers else 200), (method, path, code)
            return data

        def small(_):
            data = request("GET", "raw/document.txt")
            assert data == b"hello"
            return len(data)

        def ranges(i):
            offset = (i * 1019) % (len(binary) - 262144)
            data = request("GET", "raw/download.bin", Range=f"bytes={offset}-{offset + 262143}")
            assert data == binary[offset:offset + 262144]
            return len(data)

        def listing(i):
            data = request("GET", "resources/many/")
            assert data.count(b'"isDir":false') == size
            if i == -1:
                payload = json.loads(data)
                assert payload["numFiles"] == size and len(payload["items"]) == size
            return len(data)

        def recursive(i):
            data = request("GET", "resources/recursive/many/")
            assert data.count(b'"isDir":false') == size
            if i == -1:
                assert len(json.loads(data)) == size
            return len(data)

        def search(_):
            data = request("GET", "search/many/?query=item-000")
            assert data.count(b'"dir":false') == 100
            return len(data)

        def mixed(i):
            if i % 4:
                return ranges(i)
            payload = bytes([i % 251]) * 65536
            request("POST", f"resources/out/{i}.dat", payload)
            return len(payload)

        for name, n, total, job in [
                ("small", clients, jobs, small), ("range", clients, jobs // 2, ranges),
                ("listing", clients, jobs // 8, listing), ("recursive", clients, jobs // 8, recursive),
                ("search", min(clients, 8), jobs // 8, search), ("mixed", clients, jobs, mixed)]:
            metrics = run_phase(n, total, job)
            print(root.parent.name, name, metrics, flush=True)
            results[name] = metrics
        for i in range(0, jobs, 4):
            assert (member / "out" / f"{i}.dat").read_bytes() == bytes([i % 251]) * 65536
        assert small(0) == 5
        status = Path(f"/proc/{call.pid}/status")
        if status.exists():
            results["peak_rss_kib"] = int(next(line.split()[1] for line in status.read_text().splitlines()
                                               if line.startswith("VmHWM:")))
        return results


def summarize(runs):
    summary = {}
    for engine, phases in runs[0].items():
        out = summary[engine] = {}
        for phase, metrics in phases.items():
            if phase == "peak_rss_kib":
                out[phase] = median(run[engine][phase] for run in runs)
            else:
                out[phase] = {k: median(run[engine][phase][k] for run in runs) for k in metrics}
    return summary


def run(args, index):
    with tempfile.TemporaryDirectory() as tmp:
        folder = Path(tmp)
        commands = list(pair(folder))
        if args.baseline:
            # Use the older release's own migration, never an existing database.
            baseline = args.baseline.resolve()
            state = folder / "baseline.json"
            subprocess.run([baseline, "-d", state, "migrate", folder / "old.db"], check=True)
            root = folder / "baseline/data"
            shutil.copytree(folder / "rust/data", root)
            commands.append(("baseline", [baseline, "-d", state, "serve", "--frontend",
                                          ROOT / "frontend/dist"], root))
        # Rotate order so each executable gets a turn running first.
        n = index % len(commands)
        return {name: benchmark(cmd, root, args.full)
                for name, cmd, root in commands[n:] + commands[:n]}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--full", action="store_true", help="16 clients and a 2048-file tree")
    parser.add_argument("--report", type=Path, help="new JSON file for metrics")
    parser.add_argument("--rounds", type=int, choices=range(1, 6), default=1)
    parser.add_argument("--baseline", type=Path, help="optional older local Rust executable")
    args = parser.parse_args()
    isolated()
    versions = {"go": subprocess.check_output(["go", "version"], text=True).strip(),
                "rust": subprocess.check_output([RUST, "version"], text=True).strip()}
    if args.baseline:
        versions["baseline"] = subprocess.check_output([args.baseline.resolve(), "version"], text=True).strip()
    runs = [run(args, i) for i in range(args.rounds)]
    if args.report:
        with args.report.open("x") as output:
            json.dump({"full": args.full, "platform": platform.machine(), "versions": versions,
                       "median": summarize(runs), "runs": runs}, output, indent=2)
            output.write("\n")
