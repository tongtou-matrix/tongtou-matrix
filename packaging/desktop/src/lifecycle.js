'use strict'

const { spawn } = require('child_process')

const SHUTDOWN_MS = 3000
const FAILURE_LIMIT = 5
const TRIP_MESSAGE = '核心连续启动失败 5 次，已停止自动重启。'

function killProcessTree(child) {
  if (!child || child.fake || !child.pid) return
  if (process.platform === 'win32') {
    spawn('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore', windowsHide: true })
    return
  }
  try {
    process.kill(-child.pid, 'SIGKILL')
  } catch {
    try { process.kill(child.pid, 'SIGKILL') } catch { /* already gone */ }
  }
}

function reclaimChild(child) {
  if (!child || child.reclaimed) return
  child.reclaimed = true
  try {
    if (child.stdin && typeof child.stdin.end === 'function') child.stdin.end()
  } catch { /* closed */ }
  try {
    if (typeof child.kill === 'function') child.kill('SIGKILL')
  } catch { /* closed */ }
  killProcessTree(child)
}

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
    if (options.app && typeof options.app.releaseSingleInstanceLock === 'function') {
      options.app.releaseSingleInstanceLock()
    }
    lockHeld = false
    events.push('release-lock')
    state = 'Exit'
    events.push('Exit')
    if (cachedArgs && !tripped) {
      events.push('relaunch')
      if (typeof options.relaunch === 'function') options.relaunch(cachedArgs.slice())
    }
    if (options.app && typeof options.app.exit === 'function') options.app.exit(0)
  }

  function currentChild() {
    return typeof options.getChild === 'function' ? options.getChild() : null
  }

  return {
    state: () => state,
    events: () => events.slice(),
    lockHeld: () => lockHeld,
    stdinOpen: () => stdinOpen,
    tripped: () => tripped,
    cachedArgs: () => (cachedArgs ? cachedArgs.slice() : null),
    acquireSingleInstanceLock() {
      if (!options.app || typeof options.app.requestSingleInstanceLock !== 'function') {
        lockHeld = false
        events.push('lock-denied')
        return false
      }
      const ok = options.app.requestSingleInstanceLock() === true
      lockHeld = ok
      events.push(ok ? 'lock-acquired' : 'lock-denied')
      return ok
    },
    interceptQuit(event) {
      if (state !== 'Running') return false
      if (event && typeof event.preventDefault === 'function') event.preventDefault()
      events.push('before-quit-blocked')
      this.beginShutdown('quit')
      return true
    },
    beginShutdown(reason) {
      if (state !== 'Running') return
      state = 'Draining'
      events.push('Draining')
      events.push('reason:' + (reason || 'quit'))
      const child = currentChild()
      if (child && child.stdin && typeof child.stdin.end === 'function') {
        try { child.stdin.end() } catch { /* closed */ }
      }
      stdinOpen = false
      events.push('stdin-close')
      if (child && typeof child.once === 'function') {
        child.once('exit', () => finishCoreStopped())
      }
      timer = setTimer(() => {
        if (state !== 'Draining') return
        events.push('kill-tree')
        if (typeof options.killTree === 'function') options.killTree(child)
        else killProcessTree(child)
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

async function bootWithLimit(life, launch) {
  for (;;) {
    if (life.tripped()) throw new Error(TRIP_MESSAGE)
    try {
      return await launch()
    } catch (err) {
      reclaimChild(err && err.child)
      const msg = life.recordStartFailure()
      if (msg) {
        const wrapped = new Error(msg)
        wrapped.cause = err
        throw wrapped
      }
    }
  }
}

async function superviseCore(life, launch, onReady) {
  const core = await bootWithLimit(life, launch)
  if (onReady) onReady(core)
  if (core.child && typeof core.child.once === 'function') {
    core.child.once('exit', () => {
      if (life.state() !== 'Running') return
      const msg = life.recordStartFailure()
      if (msg) {
        if (life.state() === 'Running') life.beginShutdown('core-exit')
        return
      }
      superviseCore(life, launch, onReady).catch(() => {
        if (life.state() === 'Running') life.beginShutdown('core-exit')
      })
    })
  }
  return core
}

module.exports = {
  SHUTDOWN_MS,
  FAILURE_LIMIT,
  TRIP_MESSAGE,
  createLifecycle,
  bootWithLimit,
  superviseCore,
  killProcessTree,
  reclaimChild,
}
