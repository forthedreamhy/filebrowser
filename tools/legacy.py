"""Materialize the pinned Go reference only for optional compatibility tests."""
import atexit
import functools
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
REFERENCE = "83300a213f3dcb78318827c6c5cbc4091b774ee3"
FIXTURES = "65d07970a70eed74468006bc72996a2daf66afab"


@functools.cache
def legacy_dir():
    tmp = tempfile.TemporaryDirectory(prefix="hy-legacy-")
    atexit.register(tmp.cleanup)
    dest = Path(tmp.name)
    for revision, paths in [
        (REFERENCE, "auth cmd diskcache errors files fileutils frontend/assets.go http img "
                    "main.go rules runner search settings share storage users version go.mod go.sum"),
        (FIXTURES, "tools/fixture.go tools/powercut.go"),
    ]:
        with subprocess.Popen(["git", "archive", revision, *paths.split()], cwd=ROOT,
                              stdout=subprocess.PIPE) as archive:
            subprocess.run(["tar", "-x", "-C", dest], stdin=archive.stdout, check=True)
            if archive.wait():
                raise RuntimeError("Missing Go baseline. Fetch full main history before comparing.")
    shutil.copytree(ROOT / "frontend/dist", dest / "frontend/dist")
    return dest
