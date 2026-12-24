# Linux pack wiring

`electron-builder.yml` installs the app at `/opt/tongtou-matrix/` and copies two extra resources:

- `staging/tongtou` (produced by `TONGTOU_BIN=<go binary> node scripts/stage-tongtou.js`) becomes `resources/tongtou`. The shell spawns that path when `TONGTOU_BIN` is unset.
- `linux/tongtou-matrix-deb.apparmor` becomes `resources/apparmor/tongtou-matrix-deb`.

`deb.afterInstall` runs `linux/deb-postinst`. That script copies the profile to `/etc/apparmor.d/tongtou-matrix` and loads it with `apparmor_parser -r`. A missing profile or a missing parser fails the install. A successful load is the point the profile is in effect. This host has not executed that load.

AppImage and deb staging share `scripts/after-pack.js` for the fuse flip, then install two different wrappers. `linux/deb-exec.sh` is written to `tongtou-matrix`. It resolves its own directory with `dirname` and execs `tongtou-matrix.real`. It does not read `APPDIR`. The desktop entry stays `Exec=tongtou-matrix %U`, which is the same path the deb profile attaches to: `/opt/tongtou-matrix/tongtou-matrix`. `linux/AppRun` is the AppImage entry. It requires a non-empty `APPDIR` and execs `$APPDIR/tongtou-matrix.real`. Both wrappers keep the `unshare -Ur true` probe. Probe failure prints a diagnostic and still execs the packaged binary. Neither wrapper passes `--no-sandbox` or calls `sysctl`. The profile allows `rix` on both the deb entry and `tongtou-matrix.real`. This host has not run `apparmor_parser`.
