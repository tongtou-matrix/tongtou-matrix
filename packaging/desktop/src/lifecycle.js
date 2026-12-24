'use strict'

const SHUTDOWN_MS = 3000
const FAILURE_LIMIT = 5
const TRIP_MESSAGE = '核心连续启动失败 5 次，已停止自动重启。'

function childAlreadyExited(child) {
  return !!child && (!!child.fake || childExitObserved(child))
}

function childExitObserved(child) {
  return !!child && (child.exited === true || child.exitCode != null || child.signalCode != null)
}

function exitDetail(child) {
  const code = child && (child.exitCode != null ? child.exitCode : child.signalCode)
  return code == null ? 'signal' : String(code)
}

function latchChildExit(child) {
  if (!child || child.exitLatchArmed) return
  child.exitLatchArmed = true
  const mark = (code, signal) => {
    child.exited = true
    if (code !== undefined && child.exitCode == null) child.exitCode = code
    if (signal != null && child.signalCode == null) child.signalCode = signal
  }
  if (child.exited === true || child.exitCode != null || child.signalCode != null) child.exited = true
  if (typeof child.on === 'function') child.on('exit', mark)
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
          try {
            if (killer && typeof killer.kill === 'function') killer.kill()
          } catch { /* killer already gone */ }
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

function reclaimChild(child, deps) {
  if (!child) return Promise.resolve(false)
  if (child.reclaimPromise) return child.reclaimPromise
  child.reclaimed = true
  child.reclaimPromise = Promise.resolve().then(() => {
    if (deps && typeof deps.reclaim === 'function') {
      return Promise.resolve(deps.reclaim(child, deps)).catch(() => false)
    }
    try { if (child.stdin && typeof child.stdin.end === 'function') child.stdin.end() } catch { /* closed */ }
    try { if (typeof child.kill === 'function') child.kill('SIGKILL') } catch { /* closed */ }
    return killProcessTree(child, deps || {}).catch(() => false)
  })
  return child.reclaimPromise
}

function reclaimFor(life, child) {
  if (!child) return Promise.resolve(false)
  if (child.reclaimPromise) return child.reclaimPromise
  const budget = typeof life.shutdownBudget === 'function' ? life.shutdownBudget() : null
  const deps = budget ? Object.assign({}, budget) : {}
  if (typeof life.isolateReclaim === 'function') deps.reclaim = life.isolateReclaim
  return reclaimChild(child, deps)
}

async function settleReclaim(life, child) {
  const result = await reclaimFor(life, child)
  if (child && result === false && !childExitObserved(child)) {
    if (typeof life.keepUnconfirmed === 'function') life.keepUnconfirmed(child)
    return 'halt'
  }
  return 'ok'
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
  let launchesInFlight = 0
  let stopDeadline = 0
  let heldChild = null
  const events = []

  function launchBusy() {
    if (launchesInFlight > 0) return true
    return typeof options.launchInFlight === 'function' && options.launchInFlight() === true
  }

  function budgetLeft() {
    return Math.max(0, stopDeadline - Date.now())
  }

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
    const live = typeof options.getChild === 'function' ? options.getChild() : null
    return live || heldChild
  }

  function keepUnconfirmed(child) {
    if (child) heldChild = child
    if (state === 'Exit' || state === 'CoreStopped' || state === 'ExitUnconfirmed') return
    state = 'ExitUnconfirmed'
    events.push('exit-unconfirmed')
    if (child && childExitObserved(child)) {
      finishCoreStopped()
      return
    }
    if (child && typeof child.once === 'function') child.once('exit', () => finishCoreStopped())
  }

  function holdUnconfirmed() {
    if (state === 'Exit' || state === 'CoreStopped') return
    state = 'ExitUnconfirmed'
    events.push('exit-unconfirmed')
  }

  async function confirmStop() {
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
    const child = currentChild()
    const busy = launchBusy()
    if (!child && !busy) {
      finishCoreStopped()
      return
    }
    if (!child && busy) {
      holdUnconfirmed()
      const left = budgetLeft()
      if (left > 0) timer = setTimer(() => confirmStop(), left)
      return
    }
    if (childAlreadyExited(child) || childExitObserved(child)) {
      finishCoreStopped()
      return
    }
    events.push('kill-tree')
    const killBudget = budgetLeft()
    let treeResult
    try {
      if (child.reclaimPromise) treeResult = await child.reclaimPromise
      else {
        const killDeps = { timeoutMs: killBudget, deadline: stopDeadline }
        const pending = typeof options.killTree === 'function'
          ? Promise.resolve(options.killTree(child, killDeps)).catch(() => false)
          : killProcessTree(child, killDeps).catch(() => false)
        child.reclaimed = true
        child.reclaimPromise = pending
        treeResult = await pending
      }
    } catch {
      treeResult = false
    }
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
    if (childAlreadyExited(child) || childExitObserved(child)) {
      finishCoreStopped()
      return
    }
    if (treeResult === false) {
      holdUnconfirmed()
      return
    }
    const confirmed = await waitForChildExit(child, budgetLeft())
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
    if (confirmed && (childAlreadyExited(child) || childExitObserved(child))) finishCoreStopped()
    else holdUnconfirmed()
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
      stopDeadline = Date.now() + timeoutMs
      if (typeof options.cancelLaunch === 'function') {
        try { options.cancelLaunch() } catch { /* launch already settled */ }
      }
      const child = currentChild()
      const busy = launchBusy()
      if (child && child.stdin && typeof child.stdin.end === 'function') {
        try { child.stdin.end() } catch { /* closed */ }
      }
      stdinOpen = false
      events.push('stdin-close')
      if (!child && !busy) {
        finishCoreStopped()
        return
      }
      if (child && childExitObserved(child) && !busy) {
        finishCoreStopped()
        return
      }
      if (child && typeof child.once === 'function') {
        child.once('exit', () => finishCoreStopped())
      }
      const graceMs = Math.min(Math.floor(timeoutMs / 2), Math.max(0, timeoutMs))
      timer = setTimer(() => confirmStop(), graceMs)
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
    trackLaunch(delta) {
      launchesInFlight += delta
      if (launchesInFlight < 0) launchesInFlight = 0
    },
    shutdownBudget() {
      if (!stopDeadline) return null
      return { timeoutMs: Math.max(0, stopDeadline - Date.now()), deadline: stopDeadline }
    },
    isolateReclaim: typeof options.reclaim === 'function' ? options.reclaim : undefined,
    keepUnconfirmed,
    failureCount: () => failures,
  }
}

async function bootWithLimit(life, launch) {
  for (;;) {
    if (life.tripped()) throw new Error(TRIP_MESSAGE)
    if (life.state() !== 'Running') throw new Error('restart cancelled')
    if (typeof life.trackLaunch === 'function') life.trackLaunch(1)
    try {
      const core = await launch()
      if (life.state() !== 'Running') {
        await settleReclaim(life, core && core.child)
        throw new Error('restart cancelled')
      }
      return core
    } catch (err) {
      const child = err && err.child
      if (life.state() !== 'Running') {
        await settleReclaim(life, child)
        if (err && err.message === 'restart cancelled') throw err
        const wrapped = new Error('restart cancelled')
        wrapped.cause = err
        throw wrapped
      }
      if (err && err.message === 'restart cancelled') throw err
      if (await settleReclaim(life, child) === 'halt') throw new Error('restart cancelled')
      const msg = life.recordStartFailure()
      if (msg) {
        const wrapped = new Error(msg)
        wrapped.cause = err
        throw wrapped
      }
    } finally {
      if (typeof life.trackLaunch === 'function') life.trackLaunch(-1)
    }
  }
}

function attachExitRestart(life, core, launch, onReady) {
  if (!core || !core.child || typeof core.child.once !== 'function') return
  core.child.once('exit', (code, signal) => {
    if (life.state() !== 'Running') return
    if (code !== undefined && core.child.exitCode == null) core.child.exitCode = code
    if (signal != null && core.child.signalCode == null) core.child.signalCode = signal
    core.child.exited = true
    const restart = () => {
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
    }
    restart()
  })
}

function watchLoadExit(child) {
  if (childExitObserved(child)) {
    const promise = Promise.reject(new Error('core exited during load: ' + exitDetail(child)))
    promise.catch(() => {})
    return { promise, detach() {} }
  }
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

async function retryAfterExit(life, child, err, launch, onReady) {
  if (await settleReclaim(life, child) === 'halt') {
    const wrapped = new Error('restart cancelled')
    wrapped.cause = err
    throw wrapped
  }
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

async function superviseCore(life, launch, onReady) {
  const core = await bootWithLimit(life, launch)
  const child = core && core.child
  if (life.state() !== 'Running') {
    await settleReclaim(life, child)
    throw new Error('restart cancelled')
  }
  latchChildExit(child)
  if (childExitObserved(child)) {
    return retryAfterExit(life, child, new Error('core exited during load: ' + exitDetail(child)), launch, onReady)
  }
  const loadExit = watchLoadExit(child)
  try {
    if (onReady) await Promise.race([Promise.resolve(onReady(core)), loadExit.promise])
    if (childExitObserved(child)) {
      throw new Error('core exited during load: ' + exitDetail(child))
    }
  } catch (err) {
    loadExit.detach()
    return retryAfterExit(life, child, err, launch, onReady)
  }
  loadExit.detach()
  if (life.state() !== 'Running') {
    await settleReclaim(life, child)
    throw new Error('restart cancelled')
  }
  if (childExitObserved(child)) {
    return retryAfterExit(life, child, new Error('core exited during load: ' + exitDetail(child)), launch, onReady)
  }
  attachExitRestart(life, core, launch, onReady)
  return core
}

module.exports = {
  SHUTDOWN_MS, FAILURE_LIMIT, TRIP_MESSAGE, createLifecycle, bootWithLimit,
  superviseCore, killProcessTree, reclaimChild, waitForChildExit, latchChildExit,
}
