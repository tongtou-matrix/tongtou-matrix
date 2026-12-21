"""Run with Python 3, an existing Playwright installation and local Chromium."""
import os
from pathlib import Path
import re
import select
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
DRIVER = Path(__file__).with_suffix(".cjs")


def read_line(stream):
    if not select.select([stream], [], [], 15)[0]:
        raise TimeoutError("pairing channel timed out")
    return stream.readline().strip()


def exercise(binary, theme, output):
    with tempfile.TemporaryDirectory() as private:
        home = Path(private).resolve()
        repo = home / "sample"
        env = {"HOME": str(home), "PATH": os.environ["PATH"], "GIT_CONFIG_NOSYSTEM": "1"}
        subprocess.run(["git", "init", "-q", "-b", "trunk", repo], env=env, check=True)
        subprocess.run(["git", "-C", repo, "-c", "user.name=Sample", "-c", "user.email=sample@example.org",
                        "commit", "-qm", "fixture", "--allow-empty"], env=env, check=True)
        reader, writer = os.pipe()
        try:
            proc = subprocess.Popen([binary, "web", "--addr", "127.0.0.1:0", "--pair-fd", str(writer),
                                     "--worktree", repo, "--state-dir", home / "state"],
                                    cwd=home, env=env, pass_fds=(writer,), stdin=subprocess.DEVNULL,
                                    stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        finally:
            os.close(writer)
        code = b""
        try:
            with os.fdopen(reader, "rb") as pipe:
                code = read_line(pipe)
            base = read_line(proc.stdout)
            if not re.fullmatch(rb"[A-Za-z0-9_-]{22}", code) or not re.fullmatch(rb"http://127\.0\.0\.1:\d+/", base):
                raise RuntimeError("invalid pairing channel or startup URL")
            result = subprocess.run(["node", DRIVER, theme, base.decode(), output], input=code, timeout=90)
            result.check_returncode()
            if (home / "state/web.token").exists():
                raise RuntimeError("unexpected legacy state")
        finally:
            proc.terminate()
            rest, diag = proc.communicate(timeout=10)
            if code and (code in rest + diag or b"#token=" in rest + diag):
                raise RuntimeError("credential in process logs")


def main():
    output = ROOT / "data" / "pairing-e2e"
    output.mkdir(mode=0o700, parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as build:
        binary = Path(build) / "tongtou"
        subprocess.run(["go", "build", "-o", binary, "./cmd/tongtou"], cwd=ROOT, check=True)
        for theme in ("dark", "light", "morandi"):
            exercise(binary, theme, output)


if __name__ == "__main__":
    main()
