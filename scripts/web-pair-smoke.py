"""Check local pairing with an inherited private pipe on Unix or Windows."""
import argparse
from http.client import HTTPConnection
from http.cookies import SimpleCookie
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tempfile


def start(binary, state, writer):
    handle = writer
    options = {}
    if os.name == "nt":
        import msvcrt
        handle = msvcrt.get_osfhandle(writer)
        startup = subprocess.STARTUPINFO()
        # Popen adds the redirected standard handles to this explicit list.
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


def safe_diagnostic(raw, code):
    if code:
        raw = raw.replace(code, b"[REDACTED]")
    # A failed startup can also report credentials before the pipe is usable.
    raw = re.sub(rb"(?im)^.*(?:#token=|cookie|authorization|csrf|pairing code|instance_id).*$",
                 b"[REDACTED]", raw)
    raw = re.sub(rb"(?<![\w-])[\w-]{22}(?![\w-])", b"[REDACTED]", raw)
    return raw.decode("utf-8", "replace").strip()[:1024]


def state_diagnostic(state, code):
    details = [f"state={str(state)!r}"]
    if os.name == "nt":
        try:
            home = Path.home()
            details.append(f"home={str(home)!r} resolved_home={str(home.resolve(strict=True))!r}")
        except (OSError, RuntimeError) as exc:
            details.append(f"home resolution failed ({type(exc).__name__})")
        icacls = Path(os.environ.get("SystemRoot", r"C:\Windows")) / "System32" / "icacls.exe"
        for target in (state, state.parent):
            try:
                result = subprocess.run(
                    [icacls, target, "/L"], stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT, timeout=5, check=False)
                acl = safe_diagnostic(result.stdout, code)
                details.append(f"icacls {str(target)!r} rc={result.returncode} {acl!r}")
            except (OSError, subprocess.TimeoutExpired) as exc:
                details.append(f"icacls {str(target)!r} failed ({type(exc).__name__})")
    return ", ".join(safe_diagnostic(item.encode("utf-8", "replace"), code) for item in details)


def stop_and_collect(proc):
    if proc.poll() is None:
        proc.terminate()
    try:
        rest, diag = proc.communicate(timeout=10)
        return rest, diag, None
    except subprocess.TimeoutExpired:
        proc.kill()
        rest, diag = proc.communicate()
        return rest, diag, "shutdown timed out"


def smoke(binary, state):
    reader, writer = os.pipe()
    with os.fdopen(reader, "rb") as pipe:
        try:
            proc = start(binary, state, writer)
        except (OSError, ValueError) as exc:
            raise RuntimeError(f"startup failed ({type(exc).__name__}, {state_diagnostic(state, b'')})") from None
        code = b""
        failure = None
        try:
            code = pipe.readline(64).strip()
            url = proc.stdout.readline(128).strip()
            exercise(url.decode("ascii"), code.decode("ascii"))
        except (RuntimeError, OSError, ValueError) as exc:
            failure = str(exc) or type(exc).__name__
        finally:
            rest, diag, shutdown_error = stop_and_collect(proc)
        failure = failure or shutdown_error
        if rest or b"#token=" in diag or (code and code in diag):
            failure = failure or "unexpected startup output"
        if failure:
            reason = safe_diagnostic(failure.encode(), code)
            detail = safe_diagnostic(diag, code)
            location = state_diagnostic(state, code)
            raise RuntimeError(f"{reason} (returncode={proc.returncode}, stderr={detail!r}, {location})")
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
    elif os.name == "nt":
        # Python's 0o700 adds an OWNER RIGHTS full-control ACE. Match Go's
        # MkdirTemp for the empty parent and let OpenStateDir secure the leaf.
        root = Path.home() / ("tongtou-smoke-" + secrets.token_hex(16))
        root.mkdir()
        try:
            smoke(binary, root / "state")
        finally:
            shutil.rmtree(root)
    else:
        with tempfile.TemporaryDirectory(dir=Path.home()) as root:
            smoke(binary, Path(root) / "state")
