"""Offline download, redirect and checksum checks for both standalone Bash installers."""
import hashlib
import os
from pathlib import Path
import platform
import shutil
import subprocess
import tarfile
import tempfile

OFFICIAL = "https://github.com/tongtou-matrix/tongtou-matrix/releases/latest/download"
MIRROR = "https://mirror.example:443/tools"
RETIRED = "https://DL.TongtouMatrix.com.:443/old"
ARCH = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[platform.machine()]
ARCHIVE = f"tongtou_{platform.system().lower()}_{ARCH}.tar.gz"

CURL = r'''#!/bin/bash
set -eu
[[ $1 == -q ]] || exit 90
while [[ $1 != -o ]]; do
  [[ $1 != *L* && $1 != --location ]] || exit 91
  shift
done
url="$3"
echo "$url" >> "$HOME/requests"
case "$CASE" in
  offline) exit 22 ;;
  redirect) printf '302 https://DL.TongtouMatrix.com.:443/bad'; exit ;;
  sums-redirect)
    if [[ $url == */SHA256SUMS ]]; then printf '302 https://DL.TongtouMatrix.com.:443/bad'; exit; fi ;;
  tagged)
    if [[ $url == */latest/download/* ]]; then
      printf '302 %s' "${url%/latest/download/*}/download/v1.1.1/${url##*/}"
      exit
    elif [[ $url == https://github.com/* ]]; then
      printf '302 https://cdn.example/%s?test=1&download=1' "${url##*/}"
      exit
    fi ;;
esac
url="${url%%\?*}"
cp "$HOME/${url##*/}" "$2"
printf '200 '
'''


def run_case(script, home, name, base, entry):
    requests = home / "requests"
    requests.write_text("")
    (home / "SHA256SUMS").write_text(entry)
    dest = home / name
    env = dict(HOME=str(home), PATH=str(home), CASE=name,
               TONGTOU_INSTALL_DIR=str(dest))
    if base:
        env["TONGTOU_CN_URL" if script.name == "install-cn.sh" else "TONGTOU_BASE_URL"] = base
    result = subprocess.run(["/bin/bash", script], env=env, capture_output=True, timeout=10)
    calls = requests.read_text().splitlines()
    ok = name in ("default", "mirror", "tagged")
    expected = []
    if name not in ("retired", "http", "bad-host", "credentials", "bad-port"):
        url = base or OFFICIAL
        expected.append(f"{url}/{ARCHIVE}")
        if name == "tagged":
            url = url.replace("latest/download", "download/v1.1.1")
            expected.append(f"{url}/{ARCHIVE}")
            expected.append(f"https://cdn.example/{ARCHIVE}?test=1&download=1")
        if name not in ("offline", "redirect"):
            expected.append(f"{url}/SHA256SUMS")
        if name == "tagged":
            expected.append("https://cdn.example/SHA256SUMS?test=1&download=1")
    if ok:
        expected.append("extract")
    assert calls == expected, (name, calls, result.stderr)
    assert (result.returncode == 0) == ok, (name, result.stderr)
    assert (dest / "tongtou").exists() == ok
    if ok:
        assert (dest / "tongtou").read_bytes() == (home / "tongtou").read_bytes()
    print(script.name, "npm_present=" + str((home / "npm").exists()), name, "PASS", calls)


def exercise(script, home, npm):
    for tool in ("cp", "gzip", "uname", "tr", "awk", "install", "mkdir", "mktemp", "rm", "shasum", "sha256sum"):
        if binary := shutil.which(tool, path="/usr/bin:/bin"):
            (home / tool).symlink_to(binary)
    for filename, source in {
        "curl": CURL, "tongtou": "#!/bin/sh\necho fixture\n",
        "tar": '#!/bin/sh\necho extract >> "$HOME/requests"\nexec /usr/bin/tar "$@"\n',
        **({"npm": '#!/bin/sh\necho npm >> "$HOME/requests"\n'} if npm else {}),
    }.items():
        (home / filename).write_text(source)
        (home / filename).chmod(0o700)
    assert bool(shutil.which("npm", path=str(home))) == npm
    with tarfile.open(home / ARCHIVE, "w:gz") as archive:
        archive.add(home / "tongtou", arcname="tongtou")
    digest = hashlib.sha256((home / ARCHIVE).read_bytes()).hexdigest()
    line = f"{digest.upper()} *{ARCHIVE}\r\n"
    for name, base, entry in [
        ("default", "", line), ("tagged", "", line), ("mirror", MIRROR, line),
        ("missing", "", line.replace(ARCHIVE, ARCHIVE + ".sig")),
        ("duplicate", "", line * 2), ("extra", "", line.rstrip() + " trailing\n"),
        ("malformed", "", "z" * 64 + "  " + ARCHIVE),
        ("mismatch", "", "0" * 64 + "  " + ARCHIVE),
        ("sums-redirect", "", line), ("offline", "", line), ("redirect", "", line), ("retired", RETIRED, line),
        ("http", "http://mirror.example", line), ("bad-host", "https://.", line),
        ("credentials", "https://user@mirror.example", line),
        ("bad-port", "https://mirror.example:65536", line),
    ]:
        run_case(script, home, name, base, entry)


if __name__ == "__main__":
    for installer in ("install.sh", "install-cn.sh"):
        for present in (False, True):
            with tempfile.TemporaryDirectory() as temp:
                exercise(Path(__file__).with_name(installer).resolve(), Path(temp), present)
