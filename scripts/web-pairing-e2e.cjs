// Optional acceptance driver. Run with web-pairing-e2e.py and an existing
// Playwright installation. Never capture traces, requests or form contents.
const { chromium } = require('playwright');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const [theme, base, output] = process.argv.slice(2);
const code = fs.readFileSync(0, 'utf8').trim();
const errors = [];
const secrets = new Set([code]);
const nonces = new Set();
const pages = new Set();
let phase = 'startup';

async function inspect(page) {
  await page.waitForSelector('.stage[data-mode="trio"] .pane-select');
  const routes = await page.locator('.pane-select:visible').evaluateAll(list => list.map(el => el.value));
  assert.deepEqual(routes, ['cli:agy', 'cli:grok', 'cli:codex']);
  assert.equal(await page.evaluate(() => document.documentElement.dataset.theme), theme);
  const clean = await page.evaluate(values => {
    const data = JSON.stringify([localStorage, sessionStorage, history.state, location.href]);
    return !document.cookie && !location.hash && !location.search &&
      !/tongtou\.capability|csrf_token|instance_id|tongtou_session|tab_ticket/.test(data) &&
      !values.some(value => data.includes(value));
  }, [...secrets]);
  assert.ok(clean, 'credential persistence or URL residue');
}

async function exercise(page) {
  await page.evaluate(async () => {
    const { api, apiStream } = await import('/api.js');
    const form = new FormData();
    form.append('file', new File(['objective: synthetic sample\n'], 'sample.txt'));
    const pack = await api('/pack', form);
    const report = await api('/verify', { pack_id: pack.pack_id, anchor_sha256: pack.anchor_sha256 });
    if (report.status !== 'LOCAL_PASS') throw Error('verify');
    const input = { prompt: 'Synthetic browser check', route: 'sim:offline', transcript: true };
    const card = await api('/run/preview', input);
    const result = await api('/run/commit', { ...input, preview_id: card.preview_id, confirm: true });
    const exp = await api('/transcript/export', { session_id: result.run_id });
    if (!exp.redacted || !exp.records?.length) throw Error('export');
    let ready = false;
    const abort = new AbortController();
    await apiStream('/events', undefined, {
      snapshot: (_, id) => { ready = !!id; abort.abort(); }
    }, abort.signal).catch(err => { if (err.name !== 'AbortError') throw err; });
    if (!ready) throw Error('event stream');
    let run, done;
    await apiStream('/stream', {
      prompt: 'Synthetic stream', mode: 'solo', seats: [{ role: 'lead', route: 'sim:offline' }]
    }, { meta: info => { run = info.run_id; }, done: frame => { done = frame; } });
    if (!run || !done) throw Error('stream');
    const stop = await api('/stream/stop', { run_id: run, role: 'lead' });
    if (!stop.ok || stop.stopped || !stop.reap_confirmed || stop.progress_state !== 'cancelled') throw Error('completed stream stop');
  });
}

async function processBar(page) {
  const input = page.locator('.pane-direct-input:visible').nth(2);
  await input.fill('Synthetic progress check');
  await input.press('Enter');
  const states = [];
  const initial = page.locator('.proc-pill[data-state="active_progress"]').filter({ hasText: 'deputy_b' });
  await initial.waitFor({ state: 'visible' });
  const id = await initial.getAttribute('data-id');
  assert.match(id, /^[A-Za-z0-9_-]+$/);
  const selector = '.proc-pill[data-id="' + id + '"]';
  for (const state of ['active_progress', 'heartbeat_only', 'stalled_unknown', 'cancelling', 'cancelled']) {
    phase = state;
    const pill = page.locator(selector + '[data-state="' + state + '"]');
    await pill.waitFor({ state: 'visible', timeout: 25000 });
    assert.equal(await pill.getAttribute('data-id'), id, 'execution changed');
    assert.ok(await pill.locator('.proc-state').innerText(), 'missing state label');
    await page.waitForFunction(sel => {
      const clock = document.querySelector(sel + ' .proc-time');
      return clock && getComputedStyle(clock).fontVariantNumeric.includes('tabular-nums');
    }, selector, { timeout: 2000 });
    states.push(state);
    if (state === 'stalled_unknown') {
      const accepted = page.waitForResponse(r => r.url().endsWith('/stream/stop'));
      await pill.locator('.proc-stop').click();
      const reply = await accepted;
      assert.equal(reply.status(), 202);
      const body = await reply.json();
      assert.equal(body.progress_state, 'cancelling');
      assert.equal(body.reap_confirmed, false);
    }
  }
  const result = await page.evaluate(async id => {
    const { api } = await import('/api.js');
    const p = (await api('/processes')).processes.find(item => item.id === id);
    if (!p?.reap_confirmed || p.progress_state !== 'cancelled' || !p.last_progress_at) return false;
    const ack = await api('/stream/stop', { run_id: p.run_id, role: p.role, exec_id: p.exec_id });
    return ack.reap_confirmed && ack.progress_state === 'cancelled';
  }, id);
  assert.ok(result);
  await inspect(page);
  await page.screenshot({ path: path.join(output, theme + '-cancelled.png') });
  console.log(JSON.stringify({ theme, states, reapConfirmed: true, cookieEmpty: true, hashEmpty: true }));
}

function watch(ctx) {
  ctx.on('console', message => {
    if (message.type() === 'error') errors.push('console');
    if ([...secrets].some(value => message.text().includes(value))) errors.push('credential logged');
  });
  ctx.on('weberror', event => {
    const err = event.error();
    const frame = err.stack?.split('\n')[1]?.match(/\/[a-z_]+\.js[^)]{0,20}/)?.[0];
    errors.push([phase, err.name, frame, String(err.message).replace(/[a-zA-Z0-9_-]{16,}/g, '[redacted]').slice(0, 100)]);
  });
  ctx.on('request', request => {
    const url = new URL(request.url());
    if (url.origin !== new URL(base).origin) errors.push('unexpected origin');
    if (!url.pathname.startsWith('/api/v1/')) return;
    const h = request.headers();
    const n = h['x-tongtou-request'];
    if (!n || nonces.has(n) || !h['x-tongtou-csrf'] || !h['x-tongtou-instance']) errors.push('headers');
    nonces.add(n);
    pages.add(h['x-tongtou-csrf']);
    if (h['x-tongtou-csrf']) secrets.add(h['x-tongtou-csrf']);
    if (h['x-tongtou-instance']) secrets.add(h['x-tongtou-instance']);
  });
  ctx.on('response', response => {
    if (response.status() >= 400) errors.push(response.status() + ' ' + new URL(response.url()).pathname);
  });
}

async function run() {
  const browser = await chromium.launch({ headless: true, executablePath: process.env.CHROMIUM_PATH });
  try {
    const ctx = await browser.newContext({ viewport: { width: 1600, height: 1000 } });
    ctx.setDefaultTimeout(12000);
    watch(ctx);
    await ctx.addInitScript(({ selected, origin }) => {
      if (location.origin !== origin) return;
      localStorage.setItem('tongtou_theme_v1', selected);
      sessionStorage.setItem('tongtou.capability', 'obsolete');
    }, { selected: theme, origin: new URL(base).origin });
    phase = 'gate';
    const page = await ctx.newPage();
    await page.goto(base);
    await page.waitForSelector('#pair-code');
    assert.equal(nonces.size, 0);
    assert.ok(await page.isHidden('#shell'));
    await page.screenshot({ path: path.join(output, theme + '-gate.png') });
    phase = 'pair';
    await page.fill('#pair-code', code);
    await page.click('#pair-submit');
    await inspect(page);
    const cookies = await ctx.cookies();
    assert.equal(cookies.length, 1);
    const [cookie] = cookies;
    assert.ok(cookie.name === 'tongtou_session_' + new URL(base).port && cookie.httpOnly && cookie.sameSite === 'Strict' &&
      cookie.path === '/' && !cookie.secure);
    secrets.add(cookie.value);
    await page.screenshot({ path: path.join(output, theme + '-trio.png') });
    phase = 'quick guide and models';
    await page.click('#onboarding .ob-skip');
    assert.equal(await page.locator('#version').textContent(), '1.1.1');
    await page.click('#open-guide');
    await page.getByText(/v1\.1\.1 使用提示|Using v1\.1\.1/).waitFor();
    const commands = page.locator('pre.code-block').filter({ hasText: 'tongtou update --check' });
    assert.match(await commands.innerText(), /tongtou update --check.*GitHub Releases.*Ed25519/);
    await commands.screenshot({ path: path.join(output, theme + '-update.png') });
    await page.click('#drawer-close');
    await page.click('#open-models');
    await page.locator('.model-card').filter({ hasText: 'context_length' }).waitFor();
    await page.click('#drawer-close');
    phase = 'tab';
    const next = ctx.waitForEvent('page');
    await page.click('.new-win-btn');
    const child = await next;
    await inspect(child);
    assert.ok(await child.evaluate(() => !window.opener));
    assert.equal(pages.size, 2);
    await inspect(page);
    phase = 'worktree';
    await page.click('.proj-top-btn');
    const linked = ctx.waitForEvent('page');
    await page.locator('.worktree-row button').filter({ hasText: /新标签并行|New tab/ }).first().click();
    const parallel = await linked;
    await inspect(parallel);
    assert.ok(await parallel.evaluate(() => /^[0-9a-f]{16}$/.test(sessionStorage.getItem('tongtou.tab_worktree_id'))));
    assert.equal(pages.size, 3);
    phase = 'reload with cookie';
    await parallel.reload();
    await parallel.waitForSelector('#pair-code');
    assert.ok(await parallel.isHidden('#shell'));
    assert.equal((await ctx.cookies()).length, 1);
    await parallel.close();
    phase = 'authenticated operations';
    await exercise(child);
    await processBar(child);
    phase = 'logout';
    await child.click('#logout');
    for (const tab of [page, child]) {
      await tab.waitForSelector('#pair-code');
      await tab.reload();
      await tab.waitForSelector('#pair-code');
      assert.ok(await tab.isHidden('#shell'));
      assert.ok(await tab.evaluate(() => !location.hash && !location.search && !document.cookie));
    }
    assert.equal((await ctx.cookies()).length, 0);
    await ctx.close();
    assert.equal(errors.length, 0);
    console.log(JSON.stringify({ theme, chromium: browser.version(), pairedPages: pages.size,
      requests: nonces.size, consoleErrors: 0, pageErrors: 0, logout: true }));
  } finally {
    await browser.close();
  }
}

run().catch(err => {
  // Playwright diagnostics can include the value passed to fill().
  const reason = err.name === 'TimeoutError' ? 'timeout' : String(err.message).split('\n')[0];
  const safe = [...secrets].reduce((msg, value) => msg.replaceAll(value, '[REDACTED]'), reason);
  console.error(theme, phase, safe, errors);
  process.exitCode = 1;
});
