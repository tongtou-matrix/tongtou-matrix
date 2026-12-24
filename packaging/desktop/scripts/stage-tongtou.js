'use strict'

const path = require('path')
const { stageTongtouBinary } = require('./pack-linux')

if (require.main === module) {
  const dest = path.join(__dirname, '..', 'staging', 'tongtou')
  stageTongtouBinary(process.env.TONGTOU_BIN, dest)
  process.stdout.write(dest + '\n')
}
