'use strict'

const fs = require('fs')
const path = require('path')

function stageTongtouBinary(source, dest) {
  if (!source || !fs.existsSync(source) || !fs.statSync(source).isFile()) {
    throw new Error('TONGTOU_BIN missing')
  }
  fs.mkdirSync(path.dirname(dest), { recursive: true })
  fs.copyFileSync(source, dest)
  fs.chmodSync(dest, 0o755)
  return dest
}

function electronBinaryFromContext(context) {
  const out = context.appOutDir
  const product = context.packager.appInfo.productFilename
  if (context.electronPlatformName === 'darwin') {
    return path.join(out, product + '.app', 'Contents', 'MacOS', product)
  }
  if (context.electronPlatformName === 'win32') return path.join(out, product + '.exe')
  const execName = context.packager.executableName || 'tongtou-matrix'
  return path.join(out, execName)
}

function installLinuxLaunchProbe(appDir, appRunSource) {
  const execPath = path.join(appDir, 'tongtou-matrix')
  const realPath = execPath + '.real'
  const appRunDest = path.join(appDir, 'AppRun')
  if (!fs.existsSync(execPath) && !fs.existsSync(realPath)) {
    throw new Error('packaged linux executable missing')
  }
  fs.copyFileSync(appRunSource, appRunDest)
  fs.chmodSync(appRunDest, 0o755)
  if (!fs.existsSync(realPath)) {
    fs.renameSync(execPath, realPath)
    fs.chmodSync(realPath, 0o755)
    const probe = fs.readFileSync(appRunSource, 'utf8').replace(
      'exec "$APPDIR/tongtou-matrix" "$@"',
      'exec "$APPDIR/tongtou-matrix.real" "$@"',
    )
    if (!probe.includes('unshare -Ur true') || !probe.includes('tongtou-matrix.real')) {
      throw new Error('AppRun entry was not rewired')
    }
    if (probe.includes('--no-sandbox') || probe.includes('sysctl')) {
      throw new Error('AppRun probe contract failed')
    }
    fs.writeFileSync(execPath, probe, { mode: 0o755 })
  }
  const desktop = path.join(appDir, 'tongtou-matrix.desktop')
  if (fs.existsSync(desktop)) {
    const text = fs.readFileSync(desktop, 'utf8').replace(/^Exec=.*/m, 'Exec=AppRun %U')
    fs.writeFileSync(desktop, text)
  }
  return { appRunDest, realPath, execPath }
}

module.exports = { stageTongtouBinary, electronBinaryFromContext, installLinuxLaunchProbe }
