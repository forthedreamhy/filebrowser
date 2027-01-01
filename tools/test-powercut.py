"""Cut power to disposable Linux guests only, then boot from the same private ext4 disk."""
from legacy import legacy_dir
import argparse
import os
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

from local_servers import ROOT, isolated, pair


def initramfs(tmp, engine, cmd):
    root = tmp / "initrd"
    root.mkdir()
    for directory in ("bin", "dev", "proc", "sys", "disk", "tmp", "frontend/dist/public"):
        (root / directory).mkdir(parents=True)
    shutil.copy(ROOT / "frontend/dist/public/index.html", root / "frontend/dist/public")
    shutil.copy(shutil.which("busybox"), root / "bin/busybox")
    shutil.copy(cmd[0], root / "server")
    shutil.copy(tmp.parent / "probe", root / "probe")
    libs = subprocess.run(["ldd", cmd[0]], text=True, capture_output=True)
    if libs.returncode and "not a dynamic executable" not in libs.stderr:
        libs.check_returncode()
    for token in libs.stdout.split():
        if token.startswith("/"):
            dest = root / token.lstrip("/")
            dest.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(token, dest)
    action = "serve" if engine == "rust" else ""
    init = root / "init"
    init.write_text(f"""#!/bin/busybox sh
set -e
export PATH=/bin
/bin/busybox --install -s /bin
mount -t devtmpfs devtmpfs /dev
exec </dev/console >/dev/console 2>&1
mount -t proc proc /proc
mount -t sysfs sysfs /sys
mount -t ext4 /dev/vda /disk
ifconfig lo 127.0.0.1 up
/server -d /disk/database {action} -r /disk/data -a 127.0.0.1 -p 8888 &
/probe "$phase" {engine}
sleep 60
""")
    init.chmod(0o755)
    with (tmp / "initramfs").open("wb") as out:
        files = ["./" + str(p.relative_to(root)) for p in root.rglob("*")]
        subprocess.run(["cpio", "--quiet", "-o", "-H", "newc"], cwd=root,
                       input="\n".join(files) + "\n", text=True, stdout=out, check=True)


def boot(tmp, kernel, phase):
    target = "HY_CUT_NOW" if phase == "write" else "HY_RESTORED"
    log = tmp / (phase + ".log")
    # Only the private image is writable. No host directory or network is shared.
    command = ["qemu-system-x86_64", "-machine", "accel=tcg", "-cpu", "max", "-m", "768",
               "-display", "none", "-vga", "none", "-nic", "none", "-no-reboot", "-monitor", "none",
               "-serial", f"file:{log}", "-kernel", kernel, "-initrd", tmp / "initramfs",
               "-append", f"console=ttyS0 panic=1 random.trust_cpu=on phase={phase}",
               "-drive", f"file={tmp}/disk.raw,format=raw,if=virtio,cache=none"]
    with subprocess.Popen(command, cwd=tmp, stdin=subprocess.DEVNULL) as proc:
        try:
            deadline = time.monotonic() + 120
            while proc.poll() is None and time.monotonic() < deadline:
                if log.exists():
                    text = log.read_text(errors="replace")
                    if target in text and "\n" in text.split(target)[-1]:
                        if phase == "restore":
                            assert "EXT4-fs (vda): recovery complete" in text, "expected journal replay"
                        print(tmp.name, phase, next(line for line in text.splitlines() if target in line),
                              flush=True)
                        return
                    if "panic:" in text or "Kernel panic" in text:
                        break
                time.sleep(0.03)
            raise RuntimeError(log.read_text(errors="replace")[-4500:] if log.exists() else "guest failed")
        finally:
            # No ACPI shutdown, guest sync, or graceful service stop.
            proc.kill()
            proc.wait(timeout=15)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--kernel", type=Path, required=True, help="x86_64 Linux with built-in virtio-blk and ext4")
    kernel = parser.parse_args().kernel.resolve(strict=True)
    isolated()
    with tempfile.TemporaryDirectory() as folder:
        base = Path(folder)
        subprocess.run(["go", "build", "-o", base / "probe", "tools/powercut.go"],
                       cwd=legacy_dir(), check=True, env={**os.environ, "CGO_ENABLED": "0"})
        for engine, cmd, root in pair(base):
            tmp = root.parent
            seed = tmp / "seed"
            seed.mkdir()
            shutil.copy(cmd[2], seed / "database")
            shutil.copytree(root, seed / "data")
            disk = tmp / "disk.raw"
            with disk.open("xb") as output:
                output.truncate(256 << 20)
            subprocess.run(["mkfs.ext4", "-q", "-d", seed, disk], check=True)
            initramfs(tmp, engine, cmd)
            boot(tmp, kernel, "write")
            boot(tmp, kernel, "restore")
