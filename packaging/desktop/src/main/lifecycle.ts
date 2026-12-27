import { spawn as spawnProcess } from 'child_process'
import { closeBridgeIntake, pinShutdownAuditAnchor } from './bridge_host.js'

const SHUTDOWN_MS = 3000
const FAILURE_LIMIT = 5
const TRIP_MESSAGE = '核心连续启动失败 5 次，已停止自动重启。'

type ExitListener = (code?: unknown, signal?: unknown) => void

export interface StdinLike {
  end?: () => void
  write?: (line: string, cb?: (err?: Error | null) => void) => void
  on?: (event: string, listener: (err?: Error) => void) => void
  off?: (event: string, listener: (err?: Error) => void) => void
}

export interface CoreChild {
  pid?: number
  fake?: boolean
  exited?: boolean
  exitCode?: unknown
  signalCode?: unknown
  exitLatchArmed?: boolean
  reclaimed?: boolean
  reclaimPromise?: Promise<boolean>
  killed?: unknown
  stdin?: StdinLike | null
  stdout?: LineStream | null
  kill?: (signal?: string) => void
  on?: (event: string, listener: ExitListener) => unknown
  once?: (event: string, listener: ExitListener) => unknown
  off?: (event: string, listener: ExitListener) => unknown
}

interface LineStream {
  on(event: string, listener: (...args: unknown[]) => void): unknown
  off(event: string, listener: (...args: unknown[]) => void): unknown
}

interface TaskKiller {
  kill?: () => void
  on?: (event: string, listener: () => void) => void
}

export interface KillDeps {
  platform?: string
  spawn?: (command: string, args: readonly string[], options: { stdio: 'ignore'; windowsHide: boolean }) => TaskKiller
  timeoutMs?: number
  deadline?: number
  reclaim?: (child: CoreChild, deps: KillDeps) => boolean | Promise<boolean>
}

interface ShutdownBudget {
  timeoutMs: number
  deadline: number
}

interface AppLike {
  requestSingleInstanceLock?: () => boolean
  releaseSingleInstanceLock?: () => void
  exit?: (code?: number) => void
}

interface LifecycleOptions {
  timeoutMs?: number
  setTimer?: (fn: () => unknown, ms: number) => unknown
  clearTimer?: (id: unknown) => void
  app?: AppLike
  getChild?: () => CoreChild | null | undefined
  killTree?: (child: CoreChild, deps: KillDeps) => boolean | Promise<boolean>
  relaunch?: (argv: string[]) => void
  cancelLaunch?: () => void
  launchInFlight?: () => boolean
  drainAudit?: (timeoutMs: number) => Promise<void>
  closeIntake?: () => void
  reclaim?: (child: CoreChild, deps: KillDeps) => boolean | Promise<boolean>
}

type LifeState = 'Running' | 'Draining' | 'ExitUnconfirmed' | 'CoreStopped' | 'Exit'

function childAlreadyExited(child: CoreChild | null | undefined): boolean {
  return !!child && (!!child.fake || childExitObserved(child))
}

function childExitObserved(child: CoreChild | null | undefined): boolean {
  return !!child && (child.exited === true || child.exitCode != null || child.signalCode != null)
}

function exitDetail(child: CoreChild | null | undefined): string {
  const code = child && (child.exitCode != null ? child.exitCode : child.signalCode)
  return code == null ? 'signal' : String(code)
}

export function latchChildExit(child: CoreChild | null | undefined): void {
  if (!child || child.exitLatchArmed) return
  child.exitLatchArmed = true
  const mark = (code?: unknown, signal?: unknown) => {
    child.exited = true
    if (code !== undefined && child.exitCode == null) child.exitCode = code
    if (signal != null && child.signalCode == null) child.signalCode = signal
  }
  if (child.exited === true || child.exitCode != null || child.signalCode != null) child.exited = true
  if (typeof child.on === 'function') child.on('exit', mark)
}

export function waitForChildExit(child: CoreChild | null | undefined, ms: number): Promise<boolean> {
  if (childAlreadyExited(child)) return Promise.resolve(true)
  if (!child || typeof child.once !== 'function') return Promise.resolve(false)
  const target = child
  return new Promise((resolve) => {
    let finished = false
    const finish = (ok: boolean) => {
      if (finished) return
      finished = true
      resolve(ok)
    }
    const timer = setTimeout(() => finish(false), ms)
    target.once?.('exit', () => {
      target.exited = true
      clearTimeout(timer)
      finish(true)
    })
  })
}

export function killProcessTree(child: CoreChild | null | undefined, deps: KillDeps = {}): Promise<boolean> {
  const platform = deps.platform || process.platform
  const launch = deps.spawn || ((command: string, args: readonly string[], options: { stdio: 'ignore'; windowsHide: boolean }) => {
    return spawnProcess(command, args as string[], options) as TaskKiller
  })
  const waitMs = deps.timeoutMs ?? SHUTDOWN_MS
  if (!child || !child.pid) return Promise.resolve(false)
  if (child.fake) return Promise.resolve(true)
  const pid = child.pid
  if (platform === 'win32') {
    return new Promise((resolve) => {
      const started = Date.now()
      const left = () => Math.max(0, waitMs - (Date.now() - started))
      let killer: TaskKiller | undefined
      try {
        killer = launch('taskkill', ['/PID', String(pid), '/T', '/F'], {
          stdio: 'ignore',
          windowsHide: true,
        })
      } catch {
        resolve(false)
        return
      }
      let saw = false
      let budget: ReturnType<typeof setTimeout> | undefined
      const finish = (killerDone: boolean) => {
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
      budget = setTimeout(() => finish(false), left())
      if (!killer || typeof killer.on !== 'function') {
        finish(true)
        return
      }
      killer.on('exit', () => finish(true))
      killer.on('error', () => finish(true))
    })
  }
  try {
    process.kill(-pid, 'SIGKILL')
  } catch {
    try { process.kill(pid, 'SIGKILL') } catch { /* already gone */ }
  }
  return waitForChildExit(child, waitMs)
}

export function reclaimChild(child: CoreChild | null | undefined, deps?: KillDeps): Promise<boolean> {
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

interface LifeLike {
  shutdownBudget?: () => ShutdownBudget | null
  isolateReclaim?: KillDeps['reclaim']
  keepUnconfirmed?: (child: CoreChild) => void
  state: () => LifeState
  tripped: () => boolean
  trackLaunch?: (delta: number) => void
  recordStartFailure: () => string | null
  beginShutdown: (reason: string) => void
}

function reclaimFor(life: LifeLike, child: CoreChild | null | undefined): Promise<boolean> {
  if (!child) return Promise.resolve(false)
  if (child.reclaimPromise) return child.reclaimPromise
  const budget = typeof life.shutdownBudget === 'function' ? life.shutdownBudget() : null
  const deps: KillDeps = budget ? { timeoutMs: budget.timeoutMs, deadline: budget.deadline } : {}
  if (typeof life.isolateReclaim === 'function') deps.reclaim = life.isolateReclaim
  return reclaimChild(child, deps)
}

async function settleReclaim(life: LifeLike, child: CoreChild | null | undefined): Promise<'halt' | 'ok'> {
  const result = await reclaimFor(life, child)
  if (child && result === false && !childExitObserved(child)) {
    if (typeof life.keepUnconfirmed === 'function') life.keepUnconfirmed(child)
    return 'halt'
  }
  return 'ok'
}

export function createLifecycle(options: LifecycleOptions = {}) {
  const timeoutMs = options.timeoutMs ?? SHUTDOWN_MS
  const setTimer = options.setTimer || ((fn: () => unknown, ms: number) => setTimeout(fn, ms))
  const clearTimer = options.clearTimer || ((id: unknown) => clearTimeout(id as ReturnType<typeof setTimeout>))
  let state: LifeState = 'Running'
  let lockHeld = true
  let stdinOpen = true
  let cachedArgs: string[] | null = null
  let failures = 0
  let tripped = false
  let timer: unknown = null
  let launchesInFlight = 0
  let stopDeadline = 0
  let heldChild: CoreChild | null = null
  const events: string[] = []

  function launchBusy(): boolean {
    if (launchesInFlight > 0) return true
    return typeof options.launchInFlight === 'function' && options.launchInFlight() === true
  }

  function budgetLeft(): number {
    return Math.max(0, stopDeadline - Date.now())
  }

  let finishing = false
  let shutdownFailed = false
  let failedExitSent = false
  let auditDrainSettled = false
  function exitFailedOnce(): void {
    if (failedExitSent) return
    if (liveChild() || launchBusy()) {
      shutdownFailed = true
      tripped = true
      finishing = false
      return
    }
    failedExitSent = true
    if (options.app && typeof options.app.exit === 'function') options.app.exit(1)
  }
  function liveChild(): CoreChild | null {
    const child = currentChild()
    if (!child || childAlreadyExited(child)) return null
    return child
  }

  function noteChildExit(child: CoreChild): void {
    child.exited = true
    if (shutdownFailed && !liveChild() && !launchBusy()) {
      exitFailedOnce()
      return
    }
    finishCoreStopped()
  }

  async function finishCoreStopped(fromLaunch = false): Promise<void> {
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
    // A live child always waits. Failure exit waits until the last launch settles.
    // Successful Draining still belongs to the grace timer, so a cancelled launch
    // does not release the single-instance lock by itself.
    if (liveChild() || (shutdownFailed && launchBusy())) return
    if (fromLaunch && !shutdownFailed && state === 'Draining') return
    if (finishing) return
    finishing = true
    if (timer) clearTimer(timer)
    timer = null
    if (typeof options.drainAudit === 'function' && !auditDrainSettled) {
      try {
        await options.drainAudit(budgetLeft())
        events.push('audit-drained')
        auditDrainSettled = true
      } catch {
        shutdownFailed = true
        events.push('audit-drain-timeout')
        auditDrainSettled = true
        exitFailedOnce()
        return
      }
    }
    if (shutdownFailed) {
      events.push('shutdown-failed')
      exitFailedOnce()
      return
    }
    if (state !== 'Draining' && state !== 'ExitUnconfirmed') return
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

  function currentChild(): CoreChild | null {
    const live = typeof options.getChild === 'function' ? options.getChild() : null
    return live || heldChild
  }

  function keepUnconfirmed(child: CoreChild | null | undefined): void {
    if (child) heldChild = child
    if (state === 'Exit' || state === 'CoreStopped' || state === 'ExitUnconfirmed') return
    state = 'ExitUnconfirmed'
    events.push('exit-unconfirmed')
    if (child && childExitObserved(child)) {
      finishCoreStopped()
      return
    }
    if (child && typeof child.once === 'function') child.once('exit', () => noteChildExit(child))
  }

  function holdUnconfirmed(): void {
    if (state === 'Exit' || state === 'CoreStopped') return
    state = 'ExitUnconfirmed'
    events.push('exit-unconfirmed')
  }

  async function confirmStop(): Promise<void> {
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
    let treeResult: boolean | undefined
    try {
      if (child && child.reclaimPromise) treeResult = await child.reclaimPromise
      else if (child) {
        const killDeps: KillDeps = { timeoutMs: killBudget, deadline: stopDeadline }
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
    interceptQuit(event?: { preventDefault?: () => void } | null) {
      if (event && typeof event.preventDefault === 'function') event.preventDefault()
      if (state !== 'Running') {
        events.push('repeat-quit-blocked')
        return false
      }
      events.push('before-quit-blocked')
      this.beginShutdown('quit')
      return true
    },
    beginShutdown(reason?: string) {
      pinShutdownAuditAnchor()
      if (state !== 'Running') {
        events.push('repeat-shutdown-blocked')
        return
      }
      const stopIntake = options.closeIntake
      if (stopIntake === closeBridgeIntake || typeof stopIntake === 'function') stopIntake()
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
      if (child && typeof child.once === 'function') child.once('exit', () => noteChildExit(child))
      const graceMs = Math.min(Math.floor(timeoutMs / 2), Math.max(0, timeoutMs))
      timer = setTimer(() => confirmStop(), graceMs)
    },
    markCoreStopped() {
      const child = currentChild()
      if (child) child.exited = true
      finishCoreStopped()
    },
    secondInstance(argv: unknown) {
      cachedArgs = Array.isArray(argv) ? argv.slice() as string[] : []
      events.push('cache-argv')
    },
    onSessionEnd() {
      this.beginShutdown('session-end')
    },
    onPower(kind: string) {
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
    trackLaunch(delta: number) {
      launchesInFlight += delta
      if (launchesInFlight < 0) launchesInFlight = 0
      if (launchesInFlight !== 0) return
      if (shutdownFailed && !liveChild() && !launchBusy()) {
        exitFailedOnce()
        return
      }
      if (liveChild() || launchBusy()) return
      if (shutdownFailed || state === 'Draining' || state === 'ExitUnconfirmed') finishCoreStopped(true)
    },
    shutdownBudget(): ShutdownBudget | null {
      if (!stopDeadline) return null
      return { timeoutMs: Math.max(0, stopDeadline - Date.now()), deadline: stopDeadline }
    },
    failShutdown(reason?: unknown) {
      shutdownFailed = true
      tripped = true
      const detail = reason instanceof Error ? reason.message : 'failed'
      events.push('shutdown-failed:' + detail)
      if (state === 'Running') this.beginShutdown('shutdown-failed')
      if (currentChild() || launchBusy()) return
      exitFailedOnce()
    },
    isolateReclaim: typeof options.reclaim === 'function' ? options.reclaim : undefined,
    keepUnconfirmed,
    failureCount: () => failures,
  }
}

interface CoreHandle {
  child?: CoreChild | null
  agent?: unknown
}

type LaunchFn = () => Promise<CoreHandle>
type ReadyFn = (core: CoreHandle) => unknown

function childFrom(err: unknown): CoreChild | null | undefined {
  if (typeof err === 'object' && err !== null && 'child' in err) {
    const child = err.child
    if (child === null || typeof child === 'object') return child as CoreChild | null
  }
  return undefined
}

export async function bootWithLimit(life: ReturnType<typeof createLifecycle>, launch: LaunchFn): Promise<CoreHandle> {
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
      const child = childFrom(err)
      if (life.state() !== 'Running') {
        await settleReclaim(life, child)
        if (err instanceof Error && err.message === 'restart cancelled') throw err
        const wrapped = new Error('restart cancelled')
        wrapped.cause = err
        throw wrapped
      }
      if (err instanceof Error && err.message === 'restart cancelled') throw err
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

function attachExitRestart(life: ReturnType<typeof createLifecycle>, core: CoreHandle | null | undefined, launch: LaunchFn, onReady?: ReadyFn): void {
  if (!core || !core.child) return
  const child = core.child
  if (typeof child.once !== 'function') return
  child.once('exit', (code, signal) => {
    if (life.state() !== 'Running') return
    if (code !== undefined && child.exitCode == null) child.exitCode = code
    if (signal != null && child.signalCode == null) child.signalCode = signal
    child.exited = true
    const restart = () => {
      if (life.state() !== 'Running') return
      const msg = life.recordStartFailure()
      if (msg) {
        if (life.state() === 'Running') life.beginShutdown('core-exit')
        return
      }
      superviseCore(life, launch, onReady).catch((err: unknown) => {
        if (life.state() === 'Running' && !(err instanceof Error && err.message === 'restart cancelled')) {
          life.beginShutdown('core-exit')
        }
      })
    }
    restart()
  })
}

function watchLoadExit(child: CoreChild | null | undefined): { promise: Promise<never>; detach: () => void } {
  if (childExitObserved(child)) {
    const promise = Promise.reject(new Error('core exited during load: ' + exitDetail(child)))
    promise.catch(() => {})
    return { promise, detach() {} }
  }
  if (!child || typeof child.on !== 'function') {
    return { promise: new Promise<never>(() => {}), detach() {} }
  }
  let onExit: ExitListener | null = null
  const promise = new Promise<never>((_, reject) => {
    onExit = (code, signal) => {
      const detail = code == null ? String(signal || 'signal') : String(code)
      reject(new Error('core exited during load: ' + detail))
    }
    child.on?.('exit', onExit)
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

async function retryAfterExit(life: ReturnType<typeof createLifecycle>, child: CoreChild | null | undefined, err: unknown, launch: LaunchFn, onReady?: ReadyFn): Promise<CoreHandle> {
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

export async function superviseCore(life: ReturnType<typeof createLifecycle>, launch: LaunchFn, onReady?: ReadyFn): Promise<CoreHandle> {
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

export { SHUTDOWN_MS, FAILURE_LIMIT, TRIP_MESSAGE }
