"""Check local pairing with an inherited private pipe on Unix or Windows."""
import argparse
from http.client import HTTPConnection
from http.cookies import SimpleCookie
import json
import os
from pathlib import Path
import re
import secrets
import subprocess
import tempfile


def start(binary, state, writer):
    handle = writer
    options = {}
    if os.name == "nt":
        import msvcrt
        handle = msvcrt.get_osfhandle(writer)
        startup = subprocess.STARTUPINFO()
        startup.lpAttributeList = {"handle_list": [handle]}
        options["startupinfo"] = startup
        os.set_handle_inheritable(handle, True)
    else:
        options["pass_fds"] = (writer,)
    try:
        return subprocess.Popen(
            [binary, "web", "--addr", "127.0.0.1:0", "--state-dir", state, "--pair-fd", str(handle)],
            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            close_fds=True, **options)
    finally:
        os.close(writer)


def session_headers(cookie, data, port):
    grant = json.loads(data)
    sid = SimpleCookie(cookie)[f"tongtou_session_{port}"]
    if not (sid.value and sid["httponly"] and sid["samesite"] == "Strict" and sid["path"] == "/"
            and grant.get("csrf_token") and grant.get("instance_id")):
        raise RuntimeError("incomplete session or missing cookie protections")
    return {"Cookie": sid.key + "=" + sid.value, "X-Tongtou-CSRF": grant["csrf_token"],
            "X-Tongtou-Instance": grant["instance_id"]}


def exercise(url, code):
    match = re.fullmatch(r"http://127\.0\.0\.1:(\d+)/", url)
    if not match or not re.fullmatch(r"[\w-]{22}", code, re.ASCII):
        raise RuntimeError("invalid startup URL or private pairing channel")
    origin = url[:-1]
    session = {}

    def request(path, body=None, expected=200):
        conn = HTTPConnection("127.0.0.1", int(match[1]), timeout=8)
        headers = {"Origin": origin, "Content-Type": "application/json", **session}
        if session:
            headers["X-Tongtou-Request"] = secrets.token_urlsafe(16)
        try:
            conn.request("GET" if body is None else "POST", path,
                         None if body is None else json.dumps(body), headers)
            response = conn.getresponse()
            data = response.read()
            if response.status != expected or not data:
                raise RuntimeError(f"{path} returned {response.status}, expected {expected} with body")
            return response.getheader("Set-Cookie"), data
        finally:
            conn.close()

    request("/")
    cookie, data = request("/api/auth/pair", {"code": code})
    session.update(session_headers(cookie, data, match[1]))
    for endpoint in ("models", "history", "snapshot"):
        _, body = request("/api/v1/" + endpoint)
        if not isinstance(json.loads(body), dict):
            raise RuntimeError("invalid workbench startup response")
    _, body = request("/api/v1/processes")
    if "processes" not in json.loads(body):
        raise RuntimeError("missing process snapshot")
    request("/api/v1/auth/logout", {})
    # Send the original cookie with a fresh nonce to verify server-side revocation.
    request("/api/v1/processes", expected=401)


def smoke(binary, state):
    reader, writer = os.pipe()
    with os.fdopen(reader, "rb") as pipe:
        proc = start(binary, state, writer)
        code = b""
        try:
            code = pipe.readline(64).strip()
            url = proc.stdout.readline(128).strip()
            exercise(url.decode("ascii"), code.decode("ascii"))
        finally:
            if proc.poll() is None:
                proc.terminate()
            try:
                rest, diag = proc.communicate(timeout=10)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.communicate()
                raise
            if rest or b"#token=" in diag or (code and code in diag):
                raise RuntimeError("unexpected startup output")
    print("loopback pairing, models, history, snapshot, processes and logout OK")


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--state-dir", type=Path)
    args = parser.parse_args()
    binary = Path.cwd() / ("tongtou.exe" if os.name == "nt" else "tongtou")
    if binary.is_symlink() or not binary.is_file():
        parser.error("build the local tongtou executable first")
    if args.state_dir:
        smoke(binary, args.state_dir.resolve(strict=True))
    else:
        with tempfile.TemporaryDirectory(dir=Path.home()) as root:
            smoke(binary, Path(root) / "state")
