# Linux desktop packaging

From `packaging/desktop`, use a managed Linux builder with electron-builder
26.18.1, the compiled desktop shell and the matching hardened Linux sidecar.
Stage the sidecar with `TONGTOU_BIN` set to its absolute path.

```sh
node scripts/stage-tongtou.js --platform linux
electron-builder --linux deb AppImage --config linux/electron-builder.yml --publish never
```

The Linux configuration inherits the desktop file list. FPM uses the sanitized
product name for the install directory. The pack hook requires the name
`tongtou-matrix` so the updater, desktop launcher and profile all agree on
`/opt/tongtou-matrix/`. It checks the fuses before renaming the executable
to `tongtou-matrix.real`. The packaged Go sidecar lives at `resources/tongtou`.

To check the staged executable again without modifying it, run
`npm run verify:fuses -- dist/linux-unpacked/tongtou-matrix.real`. CI runs the pinned
reader on a temporary copy of Electron with `REQUIRE_ELECTRON_BINARY=1`.
Offline tests without the runtime use a synthetic wire and report that mode.
The eight policy bits come from `fuses.json`. The ninth slot in Electron
45.8.2 retains its original value.

## Debian package

The AppArmor 4 template attaches to the launcher and the real executable.
It permits namespace creation, local IPC and access to application state.
External CLI and workspace access need separate policy review on the target.

FPM always stages a profile. `deb.appArmorProfile` replaces its permissive
default. The install hook compares that copy with the bundled
`resources/apparmor/tongtou-matrix-deb`, loads the policy once and installs
it at `/etc/apparmor.d/tongtou-matrix`. Missing resources, an unrelated
launcher or profile, and parser failures stop installation. The launcher
follows the `/usr/bin/tongtou-matrix` symlink to locate the real binary.
Removal unloads the managed profile and removes the matching link.
Upgrades preserve both until the new package takes over.

## AppImage and input methods

`AppRun` checks the actual mount against `APPDIR` and requires an executable
beside the launcher. No AppArmor profile is installed by the AppImage.
Both launchers probe user namespaces with `unshare -Ur true`. A failed probe
is diagnostic. Chromium retains its sandbox and can refuse to start on a
restricted host. The launchers never change host policy.

Only set `TONGTOU_WAYLAND_IME=verified-45.8.2-v3` after testing the exact
Electron, compositor, text-input-v3 and CJK input method combination locally.
Use `off` or leave it unset to suppress automatic IME switches.

Before distribution, extract both packages and compare the launchers, profile
and fuse bytes. Test profile load, sandbox startup, local IPC, CJK composition,
upgrade and removal on the target. Fixture tests alone do not verify these
host behaviors.
