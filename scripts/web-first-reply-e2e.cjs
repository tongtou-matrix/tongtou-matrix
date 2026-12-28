// Offline UI regression. A fixture response is never real-provider timing evidence.
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawn, execFileSync } = require('node:child_process');
const { once } = require('node:events');
const { chromium } = require('playwright');

function line(stream) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(Error('startup timeout')), 15000);
    let value = '';
    stream.on('data', b => {
      value += b.toString();
      if (value.includes('\n')) {
        clearTimeout(timer);
        resolve(value.split('\n')[0].trim());
      }
    });
    stream.on('end', () => { clearTimeout(timer); reject(Error('startup failed')); });
  });
}

async function scenario(browser, binary, theme, one, width) {
  const home = fs.mkdtempSync(path.join(os.tmpdir(),'tt-ux-'));
  const env = {HOME:home, PATH:home+':/usr/bin:/bin', GIT_CONFIG_NOSYSTEM:'1'};
  const repo = path.join(home,'sample');
  const git = (...args) => execFileSync('git',args,{env,stdio:'ignore'});
  git('init','-q','-b','trunk',repo);
  git('-C',repo,'-c','user.name=Sample','-c','user.email=sample@example.org','commit','-qm','fixture','--allow-empty');
  const stub = () => fs.writeFileSync(path.join(home,'codex'), `#!/bin/sh
cat >/dev/null
printf '%s\\n' '{"type":"item.completed","item":{"type":"agent_message","text":"Offline fixture reply"}}' '{"type":"turn.completed","usage":{"input_tokens":1}}'
`,{mode:0o700});
  if (one) stub();
  // Node stdio pipes can be socket pairs. The server requires an actual anonymous pipe.
  const launch = `
import os, sys
reader, writer = os.pipe()
if os.fork() == 0:
    os.close(writer)
    os.write(3, os.read(reader, 128))
    os._exit(0)
os.close(reader)
os.set_inheritable(writer, True)
os.close(3)
os.execv(sys.argv[1], sys.argv[1:] + ['--pair-fd', str(writer)])
`;
  const proc = spawn('python3',['-c',launch,binary,'web','--addr','127.0.0.1:0','--worktree',repo,
    '--state-dir',path.join(home,'state'),'--locale',width===390?'zh-CN':'en'],
    {cwd:home,env,stdio:['ignore','pipe','ignore','pipe']});
  const closed = once(proc,'close');
  const ctx = await browser.newContext({viewport:{width,height:880}});
  ctx.setDefaultTimeout(10000);
  const errors = [];
  try {
    const [code,url] = await Promise.all([line(proc.stdio[3]),line(proc.stdout)]);
    assert.ok(/^[A-Za-z0-9_-]{22}$/.test(code) && /^http:\/\/127\.0\.0\.1:\d+\/$/.test(url));
    await ctx.route('**/*',route => {
      if (new URL(route.request().url()).origin === new URL(url).origin) return route.continue();
      errors.push('external request');
      return route.abort();
    });
    await ctx.addInitScript(t=>localStorage.setItem('tongtou_theme_v1',t),theme);
    const page = await ctx.newPage();
    page.on('console',msg=>{if(msg.type()==='error') errors.push('console')});
    page.on('pageerror',e=>errors.push(e.name));
    await page.goto(url);
    await page.fill('#pair-code',code);
    await page.click('#pair-submit');
    const next = page.locator('.ob-next');
    await next.click();
    assert.equal(await page.evaluate(()=>document.documentElement.dataset.theme),theme);
    if (!one) {
      await next.click();
      assert.equal(await page.locator('.ob-solo').count(),0);
      assert.ok(await next.isEnabled());
      await next.click();
      await page.click('.ob-back');
      await page.click('.ob-back');
      await page.locator('#onboarding details summary').first().click();
      assert.ok(await page.locator('#onboarding details[open] code').first().textContent());
      stub();
      await page.click('.ob-rescan');
    }
    await next.click();
    assert.deepEqual(await page.locator('.ob-seat select').evaluateAll(a=>a.map(s=>s.value)),
      ['cli:agy','cli:grok','cli:codex']);
    const solo = page.locator('.ob-solo[data-route="cli:codex"]');
    await solo.press('Enter');
    await page.locator('.stage[data-mode=solo]').waitFor();
    const input = page.locator('.pane-direct-input:visible').first();
    if (width === 390) {
      assert.ok(await input.evaluate(el => el.getBoundingClientRect().width >= 200));
      await page.locator('.rail-expand-btn').click();
      await page.locator('#rail-toggle').click();
      assert.ok(await input.evaluate(el => el.getBoundingClientRect().width >= 200));
    }
    await input.fill('Say hello');
    const response = page.waitForResponse(r=>r.url().endsWith('/api/v1/stream'));
    await input.press('Enter');
    const stream = await response;
    assert.equal(stream.status(),200);
    const sent = stream.request().postDataJSON();
    assert.equal(sent.mode,'solo');
    assert.equal(sent.permission,'read_only');
    assert.deepEqual(sent.configured_roles,['lead']);
    assert.deepEqual(sent.peer_seats,[]);
    assert.deepEqual(sent.seats.map(s=>[s.role,s.route]),[['lead','cli:codex']]);
    const frames = await stream.text();
    assert.ok(frames.includes('seat_done') && frames.includes('"status":"done"'));
    await page.getByText('Offline fixture reply',{exact:true}).first().waitFor();
    assert.ok(await page.evaluate(()=>document.cookie===''&&location.hash===''&&document.documentElement.scrollWidth<=innerWidth));
    assert.deepEqual(errors,[]);
    if(process.env.UX_IMAGES) await page.screenshot({path:path.join(process.env.UX_IMAGES,theme+'-'+width+'.png')});
    console.log(JSON.stringify({theme,width,initial:one?1:0,solo:'cli:codex',fixture:true,completed:true,cookieEmpty:true,hashEmpty:true,errors}));
  } finally {
    await ctx.close();
    proc.kill();
    await closed;
    fs.rmSync(home,{recursive:true,force:true});
  }
}

async function run() {
  const binary = path.resolve(process.argv[2]);
  const browser = await chromium.launch({headless:true,executablePath:process.env.CHROMIUM_PATH});
  try {
    for (const theme of ['dark','light','morandi']) {
      await scenario(browser,binary,theme,false,390);
      await scenario(browser,binary,theme,true,1440);
    }
  } finally { await browser.close(); }
}
run().catch(e=>{console.error(e.name,String(e.message).replace(/[A-Za-z0-9_-]{20,}/g,'[redacted]').slice(0,600),e.stack?.match(/web-first-reply-e2e.cjs:\d+/)?.[0]);process.exitCode=1;});
