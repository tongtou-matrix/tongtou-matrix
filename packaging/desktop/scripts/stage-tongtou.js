'use strict'

const path = require('path')
const { stageTongtouBinary } = require('./pack-linux')

function resolveTongtouBin(options) {
  const name = options && options.platform === 'win32' ? 'tongtou.exe' : 'tongtou'
  const fallback = path.join(String(options && options.resourcesPath || ''), name)
  if (options && options.packaged === true) return fallback
  const override = typeof (options && options.envBin) === 'string' ? options.envBin.trim() : ''
  return override || fallback
}

module.exports = { resolveTongtouBin }

if (require.main === module) {
  const dest = path.join(__dirname, '..', 'staging', 'tongtou')
  stageTongtouBinary(process.env.TONGTOU_BIN, dest)
  process.stdout.write(dest + '\n')
}
