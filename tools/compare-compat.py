"""Run Go and Rust on separate temporary file trees, never on a configured database."""
from legacy import legacy_dir
import json
import os
import socket
import subprocess
import tempfile
import time
from http.client import HTTPConnection
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
RUST = ROOT / "target/release/filebrowser-hy"
SUBTITLES = {
    "styled.srt": '\ufeff42\r\n00:00:01,7 --> 00:00:02,03 X1:4\r\n<b>Hello <i>world</i></b><br/>你好 & <u>字幕</u>\r\n\r\n77\r\n01:01:02.123 --> 01:01:04.567\r\n<font color="#FF0000">红色</font> &lt;3 &amp; &gt;\r\n',
    "colors.SRT": '4\n00:01,023 --> 00:03,346\n<font color="yellow"><i>test</i></font>\n<i>one<br>two</i>\n',
    "noindex.srt": '00:00:01 --> 00:00:05\nFirst\n\n00:00:07 --> 00:00:09\nSecond\n',
    "events.ass": r"""[Script Info]
ScriptType: v4.00+
[V4+ Styles]
Format: Name, Fontname, Fontsize, Alignment
Style: Main,Arial,26,8
[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Comment: 0,0:00:00.00,0:00:01.00,Main,,0,0,0,,comment
Dialogue: 0,0:00:01.23,0:00:05.45,Main,Alice,0,0,0,,{\an8\i1}hello, world{\i0}\Nnext & <here>
Dialogue: 1,0:00:05.6,0:00:08.00,Main,,0,0,0,,你好\h世界\nsecond
""",
    "voices.ssa": "[Events]\nFormat: Marked, End, Start, Name, Text\nDialogue: Marked=0,0:00:07.89,0:00:05.67,甲,Test, line 2\n",
    "invalid.srt": "1\nno --> invalid\nbody",
    "empty.srt": "",
    "invalid.ass": "[Events]\nDialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,Hello",
    "only-comment.ass": "[Events]\nFormat: Start, End, Text\nComment: 0:00:01.00,0:00:03.00,test",
    "plain.vtt": "WEBVTT\r\n\r\nNOTE test\r\n",
}

WS = """
const rows = [];
const ws = new WebSocket(process.env.URL, {headers: {'X-Auth': process.env.TOKEN}});
const timer=setTimeout(()=>process.exit(2), 5000);
ws.onopen=()=>{ws.send(' ');ws.send(process.env.CMD)};
ws.onmessage=e=>rows.push(e.data);
ws.onclose=()=>{clearTimeout(timer); console.log(JSON.stringify(rows))};
"""


def exercise(cmd, folder, mode):
    root = folder / "files"
    member = root / "member"
    (member / "docs").mkdir(parents=True)
    (root / "team").mkdir()
    (root / "readonly").mkdir()
    outside = folder / "other"
    outside.mkdir()
    (outside / "memo.txt").write_text("test")
    (member / "original.txt").write_text("inside")
    (member / "alias.txt").symlink_to("original.txt")
    (member / "external").symlink_to(outside)
    (member / "missing.txt").symlink_to("absent.txt")
    (member / "linked.txt").symlink_to("../../other/memo.txt")
    if mode == "default":
        for file, data in SUBTITLES.items():
            (member / file).write_text(data)
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    result = {}
    token = ""

    def request(method, path, data=None, **headers):
        conn = HTTPConnection("127.0.0.1", port, timeout=5)
        if token:
            headers["X-Auth"] = token
        if isinstance(data, dict):
            headers["Content-Type"] = "application/json"
            data = json.dumps(data)
        try:
            conn.request(method, path, data, headers)
            resp = conn.getresponse()
            return resp.status, resp.read()
        finally:
            conn.close()

    def login(name):
        status, raw = request("POST", "/api/login", {"username": name, "password": "Example-For-Fixture"})
        assert status == 200, (name, status)
        return raw.decode()

    def ws(line):
        env = dict(os.environ, URL=f"ws://127.0.0.1:{port}/api/command/docs/", TOKEN=token, CMD=line)
        output = subprocess.check_output(["node", "-e", WS], env=env, text=True, timeout=8)
        return [v.replace(str(root), "ROOT") for v in json.loads(output)]

    cmd = [*cmd, "-r", root, "-a", "127.0.0.1", "-p", str(port)]
    if mode == "override":
        cmd += ["--disableExec=true", "--followExternalSymlinks=false"]
    elif mode not in ("default", "saved"):
        cmd += ["--disableExec=false", "--followExternalSymlinks=true"]
    with subprocess.Popen(cmd, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) as proc:
        try:
            for _ in range(100):
                try:
                    if request("GET", "/health")[0] == 200:
                        break
                except ConnectionRefusedError:
                    assert proc.poll() is None, "startup failed"
                    time.sleep(0.05)
            token = login("member")
            if mode == "default":
                for file in SUBTITLES:
                    status, raw = request("GET", "/api/subtitle/" + file)
                    result[file] = (status, raw if status == 200 else None)
            result["command"] = ws("echo hello")
            status, raw = request("GET", "/api/resources/")
            assert status == 200
            result["links listed"] = sorted(
                (item["name"], item["type"], item["isDir"])
                for item in json.loads(raw)["items"] if item.get("isSymlink")
            )
            result["hook upload"] = request("POST", "/api/resources/new%20file.txt", b"hook")[0]
            result["hook ran"] = (member / "new file.txt.after_upload").is_file()
            assert result["hook ran"] == (mode in ("direct", "shell", "saved")), (cmd, mode)
            result["in-scope edit"] = request("PUT", "/api/resources/alias.txt", b"edited")[0]
            result["edited alias"] = ((member / "original.txt").read_bytes(), (member / "alias.txt").is_symlink())
            if mode in ("direct", "shell"):
                for line in ['echo "a b" c', 'pwd', 'printf "line1\\nline2\\n"', 'echo "invalid', 'date']:
                    result[line] = ws(line)
                if mode == "shell":
                    result["pipeline"] = ws("echo hello | tr a-z A-Z")
                    result["quoted pipe"] = ws('echo "x | y"')
                    result["redirect"] = ws('echo "A B" > "a b.txt"')
                    result["append"] = ws('echo "end" >> "a b.txt"')
                    result["read redirected"] = ws('cat < "a b.txt"')
                    result["redirected bytes"] = (member / "docs/a b.txt").read_bytes()
                token = login("readonly")
                result["permission"] = ws("echo hello")
                token = login("member")
            for name in ("alias.txt", "external/memo.txt", "linked.txt"):
                status, raw = request("GET", "/api/raw/" + name)
                result["read " + name] = (status, raw if status == 200 else None)
            for name in ("external", "linked.txt"):
                status, raw = request("GET", "/api/resources/" + name)
                obj = json.loads(raw) if status == 200 else {}
                result["metadata " + name] = (status, obj.get("name"), obj.get("isDir"), obj.get("isSymlink"))
            result["create"] = request("POST", "/api/resources/external/new.txt", b"new")[0]
            result["created"] = (outside / "new.txt").exists()
            if mode == "direct":
                status, raw = request("POST", "/api/share/external", {"expires": "1", "unit": "hours"})
                result["share"] = status
                if status == 200:
                    result["share download"] = request("GET", "/api/public/dl/" + json.loads(raw)["hash"] + "/memo.txt")
                result["update"] = request("PUT", "/api/resources/linked.txt", b"changed")[0]
                result["after update"] = ((outside / "memo.txt").read_text(), (member / "linked.txt").is_symlink())
                result["delete"] = request("DELETE", "/api/resources/linked.txt")[0]
                result["target survives"] = (outside / "memo.txt").is_file()
        finally:
            proc.terminate()
            proc.wait(timeout=10)
    return result


if __name__ == "__main__":
    os.chdir(ROOT)
    for key in list(os.environ):
        if key.startswith("FB_"):
            del os.environ[key]
    count = 0
    differences = 0
    with tempfile.TemporaryDirectory() as tmp:
        ref = Path(tmp) / "reference"
        subprocess.run(["go", "build", "-o", ref, "."], cwd=legacy_dir(), check=True)
        for mode in ("default", "direct", "shell", "isolated", "saved", "override"):
            base = Path(tmp) / mode
            base.mkdir()
            old, new = base / "source.db", base / "state.json"
            subprocess.run(["go", "run", "tools/fixture.go", old, mode], cwd=legacy_dir(), check=True)
            subprocess.run([RUST, "-d", new, "migrate", old], check=True)
            expected = exercise([ref, "-d", old], base / "go", mode)
            actual = exercise([RUST, "-d", new, "serve"], base / "rust", mode)
            assert expected["command"] == (["hello"] if mode in ("direct", "shell", "saved") else ["Command not allowed."])
            assert expected["created"] == (mode in ("direct", "shell", "saved"))
            for key in expected.keys() | actual.keys():
                count += 1
                if expected.get(key) != actual.get(key):
                    print(mode, key, expected.get(key), actual.get(key), flush=True)
                    differences += 1
    assert differences == 0, f"{differences} differences"
    print(f"Go and Rust agree on {count} command, symlink and subtitle checks")
