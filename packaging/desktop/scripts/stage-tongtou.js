'use strict'

const path = require('path')
const { stageTongtouBinary } = require('./pack-linux')

function sidecarFileName(platform) {
  return platform === 'win32' ? 'tongtou.exe' : 'tongtou'
}

function resolveTongtouBin(options) {
  const name = sidecarFileName(options && options.platform)
  const fallback = path.join(String(options && options.resourcesPath || ''), name)
  if (options && options.packaged === true) return fallback
  const override = typeof (options && options.envBin) === 'string' ? options.envBin.trim() : ''
  return override || fallback
}

function platformFromArgv(argv, fallback) {
  const args = Array.isArray(argv) ? argv : []
  for (let i = 0; i < args.length; i += 1) {
    const arg = String(args[i])
    if (arg === '--platform' && args[i + 1]) return String(args[i + 1])
    if (arg.startsWith('--platform=')) return arg.slice('--platform='.length)
  }
  return fallback || process.platform
}

function assertPlatform(platform) {
  if (platform !== 'win32' && platform !== 'darwin' && platform !== 'linux') {
    throw new Error('stage-tongtou: platform must be win32, darwin, or linux')
  }
  return platform
}

function cliDest(stagingDir, argv, fallback) {
  return path.join(stagingDir, sidecarFileName(assertPlatform(platformFromArgv(argv, fallback))))
}

module.exports = { resolveTongtouBin, sidecarFileName, platformFromArgv, cliDest }

if (require.main === module) {
  let dest = ''
  try {
    dest = cliDest(path.join(__dirname, '..', 'staging'), process.argv.slice(2))
  } catch (err) {
    process.stderr.write(String(err && err.message ? err.message : err) + '\n')
    process.exit(2)
  }
  stageTongtouBinary(process.env.TONGTOU_BIN, dest)
  process.stdout.write(dest + '\n')
}
