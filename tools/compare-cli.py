"""Compare the offline CLI on synthetic stores, including cross-language imports."""
from legacy import legacy_dir
import json
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
RUST = ROOT / "target/release/filebrowser-hy"
EXAMPLE = "Local-Fixture-2027"


def exercise(binary, directory, source):
    directory.mkdir()
    (directory / "docs").mkdir()
    results = {}

    def run(*args, db="test.db", success=True):
        proc = subprocess.run([binary, "-d", db, *args], cwd=directory, capture_output=True, timeout=15)
        key = db + " " + " ".join(str(a).replace(EXAMPLE, "<fixture>") for a in args)
        assert key not in results
        assert (proc.returncode == 0) == success, (binary.name, key, proc.stderr[-200:])
        results[key] = success
        return proc.stdout

    def snapshot(category, name, db="test.db"):
        file = name + ".json"
        run(category, "export", file, db=db)
        value = json.loads((directory / file).read_bytes())
        if category == "config":
            # Keys are private to each database and deliberately regenerated.
            value["settings"].pop("key", None)
        else:
            for user in value:
                assert user.pop("password").startswith("$2")
            value.sort(key=lambda user: user["id"])
        results[name] = value

    run("version")
    run("docs", "--out", "docs")
    pages = sorted(p.name for p in (directory / "docs").glob("*.md"))
    results["documentation"] = [p for p in pages if p not in {
        "filebrowser-migrate.md", "filebrowser-init.md", "filebrowser-serve.md"}]
    for shell in ("bash", "fish", "powershell", "zsh"):
        script = run("completion", shell)
        assert len(script) > 500 and b"filebrowser" in script, shell
    assert not (directory / "test.db").exists()
    run("config", "init")
    snapshot("config", "defaults")
    run("config", "set", "-p", "8800", "-a", "127.0.0.1", "-b", "/drive", "-r", "files",
        "-l", "stdout", "--fileMode", "0600", "--dirMode", "0700", "--locale", "zh-cn",
        "--branding.name", "Local Drive", "--branding.disableExternal", "--disableThumbnails",
        "--tus.retryCount", "3", "--disableTypeDetectionByHeader", "--tokenExpirationTime", "3h")
    run("users", "add", "owner", EXAMPLE, "--perm.admin")
    run("users", "add", "writer", EXAMPLE, "--scope", "/personal", "--perm.delete=false",
        "--sorting.by", "size", "--singleClick", "--viewMode", "mosaic")
    run("users", "add", "owner", EXAMPLE, success=False)
    run("users", "ls")
    run("users", "find", "writer")
    run("users", "update", "2", "-u", "editor", "--locale", "fr", "--hideDotfiles")
    run("rules", "add", "/private")
    run("rules", "add", "^/notes/.*", "-r", "-a", "-u", "editor")
    run("rules", "add", "/draft", "-i", "2")
    run("rules", "ls", "-u", "editor")
    run("cmds", "add", "after_upload", "echo", "upload", "complete")
    run("cmds", "ls")
    snapshot("config", "configured")
    snapshot("users", "accounts")
    run("config", "export", "config.yaml")
    run("users", "export", "users.yml")
    run("rules", "rm", "1", "--index", "1", "-u", "editor")
    run("cmds", "rm", "after_upload", "0")
    snapshot("config", "after_remove")
    snapshot("users", "after_rule")
    run("users", "rm", "editor")
    snapshot("users", "after_user")
    for tag, config, users in [("yaml", "config.yaml", "users.yml"),
                               ("json", "configured.json", "accounts.json")]:
        new = tag + ".db"
        run("config", "import", source / config, db=new)
        run("users", "import", source / users, db=new)
        snapshot("config", tag + "_settings", new)
        snapshot("users", tag + "_accounts", new)
        run("users", "import", source / users, "--overwrite", db=new)
    return results


def compare(path, expected, actual):
    if isinstance(expected, dict) and isinstance(actual, dict):
        for k in sorted(expected.keys() | actual.keys()):
            if k not in expected or k not in actual:
                yield path + "/" + k + " missing"
            else:
                yield from compare(path + "/" + k, expected[k], actual[k])
    elif isinstance(expected, list) and isinstance(actual, list) and len(expected) == len(actual):
        for i, (left, right) in enumerate(zip(expected, actual)):
            yield from compare(f"{path}/{i}", left, right)
    elif expected != actual or type(expected) is not type(actual):
        yield f"{path} differs"


if __name__ == "__main__":
    os.chdir(ROOT)
    for name in list(os.environ):
        if name.startswith("FB_"):
            del os.environ[name]
    with tempfile.TemporaryDirectory() as folder:
        tmp = Path(folder)
        reference = tmp / "filebrowser"
        subprocess.run(["go", "build", "-o", reference, "."], cwd=legacy_dir(), check=True)
        expected = exercise(reference, tmp / "go", tmp / "go")
        actual = exercise(RUST, tmp / "rust", tmp / "go")
        # Exercise the opposite direction as well. Only generated, offline data is used.
        for tag, cfg, accounts in [("yaml", "config.yaml", "users.yml"),
                                   ("json", "configured.json", "accounts.json")]:
            for category, name, suffix in [("config", cfg, "settings"), ("users", accounts, "accounts")]:
                dest = tmp / "rust" / name
                cmd = [reference, "-d", tag + "-roundtrip.db", category]
                subprocess.run([*cmd, "import", dest], cwd=tmp, capture_output=True, check=True)
                out = f"{tag}_{suffix}.json"
                subprocess.run([*cmd, "export", out], cwd=tmp, capture_output=True, check=True)
                value = json.loads((tmp / out).read_bytes())
                if category == "config":
                    value["settings"].pop("key", None)
                else:
                    for user in value:
                        assert user.pop("password").startswith("$2")
                    value.sort(key=lambda row: row["id"])
                expected["reverse " + out] = expected[f"{tag}_{suffix}"]
                actual["reverse " + out] = value
        differences = list(compare("", expected, actual))
        assert not differences, "\n".join(differences)
        print(f"Go and Rust agree on {len(expected)} CLI checks")
