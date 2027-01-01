"""Deterministic overlapping TUS requests for local single and multi-process tests."""
import time
from contextlib import contextmanager
from http.client import HTTPConnection

CHUNK = {"Content-Type": "application/offset+octet-stream"}


def patch(call, token, path, offset, body):
    return call("PATCH", path, token, body, **CHUNK, **{"Upload-Offset": str(offset)})


@contextmanager
def pending(call, token, url):
    """Wait for HTTP 100 Continue instead of guessing when the server starts reading."""
    c = HTTPConnection("127.0.0.1", call.port, timeout=15)
    try:
        c.putrequest("PATCH", url)
        for k, v in {**CHUNK, "X-Auth": token, "Upload-Offset": "3",
                     "Transfer-Encoding": "chunked", "Expect": "100-continue"}.items():
            c.putheader(k, v)
        c.endheaders()
        with c.sock.makefile("rb", buffering=0) as interim:
            assert interim.readline().split()[1] == b"100"
            while interim.readline() not in (b"\r\n", b""):
                pass
        yield c
    finally:
        c.close()


def interrupted(call, other, token):
    name = "interrupted-local.bin" if call.port == other.port else "interrupted-shared.bin"
    url = "/api/tus/" + name
    assert call("POST", "/api/resources/" + name, token, b"original")[0] == 200
    assert call("POST", url + "?override=true", token, **{"Upload-Length": "8"})[0] == 201
    assert patch(call, token, url, 0, b"old")[0] == 204
    with pending(call, token, url) as c:
        # Close after one HTTP chunk without the terminating zero chunk.
        c.send(b"2\r\nxx\r\n")
    for _ in range(100):
        status, _, headers = other("HEAD", url, token)
        if status != 423:
            break
        time.sleep(0.02)
    assert (status, headers.get("Upload-Offset")) == (200, "3")
    assert other("GET", "/api/raw/" + name, token)[:2] == (200, b"original")
    assert patch(other, token, url, 3, b"final")[0] == 204
    assert other("GET", "/api/raw/" + name, token)[:2] == (200, b"oldfinal")


def paused(call, other, token):
    url = "/api/tus/paused.bin"
    assert call("POST", url, token, **{"Upload-Length": "8"})[0] == 201
    assert patch(call, token, url, 0, b"old")[0] == 204
    observed = {}
    with pending(call, token, url) as c:
        for method in ("HEAD", "GET", "PATCH", "POST", "DELETE"):
            observed["held " + method] = other(method, url + "?override=true", token, b"",
                                                **CHUNK, **{"Upload-Length": "8", "Upload-Offset": "3"})[0]
        independent = "/api/tus/independent.bin"
        observed["other post"] = other("POST", independent, token, **{"Upload-Length": "1"})[0]
        observed["other patch"] = patch(other, token, independent, 0, b"x")[0]
        c.send(b"7\r\ntoolong\r\n0\r\n\r\n")
        response = c.getresponse()
        observed["overflow"] = response.status
        response.read()
    observed["rollback"] = other("HEAD", url, token)[2].get("Upload-Offset")
    observed["retry"] = patch(other, token, url, 3, b"final")[0]
    observed["retry content"] = other("GET", "/api/raw/paused.bin", token)[1]
    return observed
