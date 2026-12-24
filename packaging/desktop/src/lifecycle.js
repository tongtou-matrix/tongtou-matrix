'use strict'

const SHUTDOWN_MS = 3000
const FAILURE_LIMIT = 5
const TRIP_MESSAGE = '核心连续启动失败 5 次，已停止自动重启。'

function childAlreadyExited(child) {
  if (!child) return false
  if (child.fake) return true
  if (child.exited === true) return true
  if (child.exitCode != null) return true
  if (child.signalCode != null) return true
  return false
}

function waitForChildExit(child, ms) {
  if (childAlreadyExited(child)) return Promise.resolve(true)
  if (!child || typeof child.once !== 'function') return Promise.resolve(false)
  return new Promise((resolve) => {
    let finished = false
    const finish = (ok) => {
      if (finished) return
      finished = true
      resolve(ok)
    }
    const timer = setTimeout(() => finish(false), ms)
    child.once('exit', () => {
      child.exited = true
      clearTimeout(timer)
      finish(true)
    })
  })
}

function killProcessTree(child, deps = {}) {
  const platform = deps.platform || process.platform
  const launch = deps.spawn || require('child_process').spawn
  const waitMs = deps.timeoutMs ?? SHUTDOWN_MS
  if (!child || !child.pid) return Promise.resolve(false)
  if (child.fake) return Promise.resolve(true)
  if (platform === 'win32') {
    return new Promise((resolve) => {
      const started = Date.now()
      const left = () => Math.max(0, waitMs - (Date.now() - started))
      let killer
      try {
        killer = launch('taskkill', ['/PID', String(child.pid), '/T', '/F'], {
          stdio: 'ignore',
          windowsHide: true,
        })
      } catch {
        resolve(false)
        return
      }
      let saw = false
      const finish = (killerDone) => {
        if (saw) return
        saw = true
        clearTimeout(budget)
        if (!killerDone) {
          resolve(false)
          return
        }
        resolve(waitForChildExit(child, left()))
      }
      const budget = setTimeout(() => finish(false), left())
      if (!killer || typeof killer.on !== 'function') {
        finish(true)
        return
      }
      killer.on('exit', () => finish(true))
      killer.on('error', () => finish(true))
    })
  }
  try {
    process.kill(-child.pid, 'SIGKILL')
  } catch {
    try { process.kill(child.pid, 'SIGKILL') } catch { /* already gone */ }
  }
  return waitForChildExit(child, waitMs)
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
  killProcessTree(child).catch(() => {})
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
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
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

  async function confirmStop(child) {
    if (state !== 'Draining') return
    events.push('kill-tree')
    let treeResult
    try {
      if (typeof options.killTree === 'function') treeResult = await options.killTree(child)
      else treeResult = await killProcessTree(child, { timeoutMs })
    } catch {
      treeResult = false
    }
    if (state !== 'Draining') return
    if (childAlreadyExited(child)) {
      finishCoreStopped()
      return
    }
    if (treeResult === false) {
      state = 'ExitUnconfirmed'
      events.push('exit-unconfirmed')
      return
    }
    const confirmed = await waitForChildExit(child, timeoutMs)
    if (state !== 'Draining') return
    if (confirmed && childAlreadyExited(child)) finishCoreStopped()
    else {
      state = 'ExitUnconfirmed'
      events.push('exit-unconfirmed')
    }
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
      if (event && typeof event.preventDefault === 'function') event.preventDefault()
      if (state !== 'Running') {
        events.push('repeat-quit-blocked')
        return false
      }
      events.push('before-quit-blocked')
      this.beginShutdown('quit')
      return true
    },
    beginShutdown(reason) {
      if (state !== 'Running') {
        events.push('repeat-shutdown-blocked')
        return
      }
      state = 'Draining'
      events.push('Draining')
      events.push('reason:' + (reason || 'quit'))
      if (typeof options.cancelLaunch === 'function') {
        try { options.cancelLaunch() } catch { /* launch already settled */ }
      }
      const child = currentChild()
      if (child && child.stdin && typeof child.stdin.end === 'function') {
        try { child.stdin.end() } catch { /* closed */ }
      }
      stdinOpen = false
      events.push('stdin-close')
      if (child && typeof child.once === 'function') {
        child.once('exit', () => finishCoreStopped())
      }
      timer = setTimer(() => confirmStop(child), timeoutMs)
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
    if (life.state() !== 'Running') throw new Error('restart cancelled')
    try {
      const core = await launch()
      if (life.state() !== 'Running') {
        reclaimChild(core && core.child)
        throw new Error('restart cancelled')
      }
      return core
    } catch (err) {
      const child = err && err.child
      if (life.state() !== 'Running') {
        reclaimChild(child)
        if (err && err.message === 'restart cancelled') throw err
        const wrapped = new Error('restart cancelled')
        wrapped.cause = err
        throw wrapped
      }
      if (err && err.message === 'restart cancelled') throw err
      reclaimChild(child)
      const msg = life.recordStartFailure()
      if (msg) {
        const wrapped = new Error(msg)
        wrapped.cause = err
        throw wrapped
      }
    }
  }
}

function attachExitRestart(life, core, launch, onReady) {
  if (!core || !core.child || typeof core.child.once !== 'function') return
  core.child.once('exit', () => {
    if (life.state() !== 'Running') return
    const msg = life.recordStartFailure()
    if (msg) {
      if (life.state() === 'Running') life.beginShutdown('core-exit')
      return
    }
    superviseCore(life, launch, onReady).catch((err) => {
      if (life.state() === 'Running' && !(err && err.message === 'restart cancelled')) {
        life.beginShutdown('core-exit')
      }
    })
  })
}

function watchLoadExit(child) {
  if (!child || typeof child.on !== 'function') {
    return { promise: new Promise(() => {}), detach() {} }
  }
  let onExit = null
  const promise = new Promise((_, reject) => {
    onExit = (code, signal) => {
      const detail = code == null ? String(signal || 'signal') : String(code)
      reject(new Error('core exited during load: ' + detail))
    }
    child.on('exit', onExit)
  })
  promise.catch(() => {})
  return {
    promise,
    detach() {
      if (onExit && typeof child.off === 'function') child.off('exit', onExit)
      onExit = null
    },
  }
}

async function superviseCore(life, launch, onReady) {
  const core = await bootWithLimit(life, launch)
  if (life.state() !== 'Running') {
    reclaimChild(core && core.child)
    throw new Error('restart cancelled')
  }
  const loadExit = watchLoadExit(core && core.child)
  try {
    if (onReady) await Promise.race([Promise.resolve(onReady(core)), loadExit.promise])
  } catch (err) {
    loadExit.detach()
    reclaimChild(core && core.child)
    if (life.state() !== 'Running') {
      const wrapped = new Error('restart cancelled')
      wrapped.cause = err
      throw wrapped
    }
    const msg = life.recordStartFailure()
    if (msg) {
      if (life.state() === 'Running') life.beginShutdown('start-failed')
      const wrapped = new Error(msg)
      wrapped.cause = err
      throw wrapped
    }
    return superviseCore(life, launch, onReady)
  }
  loadExit.detach()
  if (life.state() !== 'Running') {
    reclaimChild(core && core.child)
    throw new Error('restart cancelled')
  }
  attachExitRestart(life, core, launch, onReady)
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
  waitForChildExit,
}
