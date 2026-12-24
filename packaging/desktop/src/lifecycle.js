'use strict'

const SHUTDOWN_MS = 3000
const FAILURE_LIMIT = 5
const TRIP_MESSAGE = '核心连续启动失败 5 次，已停止自动重启。'

function createLifecycle(options = {}) {
  const timeoutMs = options.timeoutMs ?? SHUTDOWN_MS
  const setTimer = options.setTimer || ((fn, ms) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer || ((id) => clearTimeout(id))
  let state = 'Running'
  let lockHeld = true
  let stdinOpen = true
  let cachedArgs = null
  let failures = 0
  let tripped = false
  let timer = null
  const events = []

  function finishCoreStopped() {
    if (state !== 'Draining') return
    if (timer) clearTimer(timer)
    timer = null
    state = 'CoreStopped'
    events.push('CoreStopped')
    lockHeld = false
    events.push('release-lock')
    state = 'Exit'
    events.push('Exit')
    if (cachedArgs) events.push('relaunch')
  }

  return {
    state: () => state,
    events: () => events.slice(),
    lockHeld: () => lockHeld,
    stdinOpen: () => stdinOpen,
    tripped: () => tripped,
    cachedArgs: () => (cachedArgs ? cachedArgs.slice() : null),
    beginShutdown(reason) {
      if (state !== 'Running') return
      state = 'Draining'
      events.push('Draining')
      events.push('reason:' + (reason || 'quit'))
      stdinOpen = false
      events.push('stdin-close')
      timer = setTimer(() => {
        if (state !== 'Draining') return
        events.push('kill-tree')
        if (typeof options.killTree === 'function') options.killTree()
        finishCoreStopped()
      }, timeoutMs)
    },
    markCoreStopped() {
      finishCoreStopped()
    },
    secondInstance(argv) {
      cachedArgs = Array.isArray(argv) ? argv.slice() : []
      events.push('cache-argv')
    },
    onSessionEnd() {
      this.beginShutdown('session-end')
    },
    onPower(kind) {
      this.beginShutdown('power:' + kind)
    },
    recordStartFailure() {
      if (tripped) return TRIP_MESSAGE
      failures += 1
      if (failures >= FAILURE_LIMIT) {
        tripped = true
        return TRIP_MESSAGE
      }
      return null
    },
  }
}

module.exports = { SHUTDOWN_MS, FAILURE_LIMIT, TRIP_MESSAGE, createLifecycle }
