# Linux pack wiring

`electron-builder.yml` installs the app at `/opt/tongtou-matrix/` and copies two extra resources:

- `staging/tongtou` (produced by `TONGTOU_BIN=<go binary> node scripts/stage-tongtou.js`) becomes `resources/tongtou`. The shell spawns that path when `TONGTOU_BIN` is unset.
- `linux/tongtou-matrix-deb.apparmor` becomes `resources/apparmor/tongtou-matrix-deb`.

`deb.afterInstall` runs `linux/deb-postinst`. That script copies the profile to `/etc/apparmor.d/tongtou-matrix` and loads it with `apparmor_parser -r`. A missing profile or a missing parser fails the install. A successful load is the point the profile is in effect. This host has not executed that load.

AppImage and deb staging share `scripts/after-pack.js`. On Linux it flips the eight fuses, reads them back, and installs `linux/AppRun` as `AppRun` plus a `tongtou-matrix` wrapper that execs `tongtou-matrix.real`. The wrapper keeps the `unshare -Ur true` probe. Probe failure prints a diagnostic and still execs the packaged binary. The wrapper does not pass `--no-sandbox` and does not call `sysctl`.
