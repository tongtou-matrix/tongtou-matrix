'use strict'

const path = require('path')
const { applyFuses } = require('./apply-fuses')
const { electronBinaryFromContext, installLinuxLaunchProbe } = require('./pack-linux')

async function afterPack(context) {
  const binary = electronBinaryFromContext(context)
  await applyFuses(binary)
  if (context.electronPlatformName === 'linux') {
    installLinuxLaunchProbe(context.appOutDir, path.join(__dirname, '..', 'linux', 'AppRun'))
  }
}

module.exports = afterPack
