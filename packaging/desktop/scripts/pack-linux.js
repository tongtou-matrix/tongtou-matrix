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

function assertProbeContract(text, kind) {
  if (!text.includes('unshare -Ur true') || !text.includes('tongtou-matrix.real')) {
    throw new Error(kind + ' entry was not rewired')
  }
  if (text.includes('--no-sandbox') || text.includes('sysctl')) {
    throw new Error(kind + ' probe contract failed')
  }
}

function installLinuxLaunchProbe(appDir, appRunSource) {
  const execPath = path.join(appDir, 'tongtou-matrix')
  const realPath = execPath + '.real'
  const appRunDest = path.join(appDir, 'AppRun')
  const debSource = path.join(path.dirname(appRunSource), 'deb-exec.sh')
  if (!fs.existsSync(realPath)) {
    if (!fs.existsSync(execPath)) throw new Error('packaged linux executable missing')
    fs.renameSync(execPath, realPath)
    fs.chmodSync(realPath, 0o755)
  }
  const deb = fs.readFileSync(debSource, 'utf8')
  const appRun = fs.readFileSync(appRunSource, 'utf8')
  assertProbeContract(deb, 'deb')
  assertProbeContract(appRun, 'AppImage')
  if (deb.includes('APPDIR')) throw new Error('deb entry depends on APPDIR')
  if (!appRun.includes('"$APPDIR/tongtou-matrix.real"')) {
    throw new Error('AppImage entry missing APPDIR')
  }
  fs.writeFileSync(execPath, deb, { mode: 0o755 })
  fs.writeFileSync(appRunDest, appRun, { mode: 0o755 })
  const desktop = path.join(appDir, 'tongtou-matrix.desktop')
  if (fs.existsSync(desktop)) {
    const text = fs.readFileSync(desktop, 'utf8').replace(/^Exec=.*/m, 'Exec=tongtou-matrix %U')
    fs.writeFileSync(desktop, text)
  }
  return { appRunDest, realPath, execPath }
}

module.exports = { stageTongtouBinary, electronBinaryFromContext, installLinuxLaunchProbe }
