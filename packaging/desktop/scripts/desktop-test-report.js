'use strict'

module.exports = async function* desktopTestReport(source) {
  for await (const event of source) {
    if (event.type !== 'test:pass' && event.type !== 'test:fail') continue
    const data = event.data || {}
    const details = data.details || {}
    const error = details.error || null
    yield JSON.stringify({
      type: event.type,
      name: data.name,
      nesting: data.nesting,
      skip: data.skip ?? null,
      todo: data.todo ?? null,
      failureType: error && error.failureType || null,
    }) + '\n'
  }
}
