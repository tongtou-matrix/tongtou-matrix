package main

import (
	"bytes"
	"context"
	"os/exec"
	"testing"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/web"
)

// Run the real browser session module with a deterministic clock, no network
// or browser profile. The Go-only build remains independent of Node.
func TestW5BrowserSession(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node unavailable")
	}
	source, err := web.Assets.ReadFile("auth.js")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, node, "--input-type=module", "-e", browserSessionFixture)
	cmd.Stdin = bytes.NewReader(source)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("browser session: %v\n%s", err, out)
	}
	if string(out) != "ok" {
		t.Fatalf("browser session did not complete: %q", out)
	}
}

const browserSessionFixture = `
import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import {webcrypto} from 'node:crypto';
const source = 'data:text/javascript;base64,' + readFileSync(0).toString('base64');
const origin = Date.UTC(2026, 0, 1);
const stamp = minutes => new Date(origin + minutes * 60000).toISOString();
const fields = {}, messages = [], store = new Map();
let timer, channel, reloads = 0;
Date.now = () => origin;
globalThis.crypto ??= webcrypto;
Object.assign(globalThis, {
  window: {addEventListener(){}, removeEventListener(){}},
  document: {body: {replaceChildren(){}}, getElementById: id => fields[id] ??= {focus(){}}},
  history: {replaceState(){}}, location: {pathname:'/', reload(){ reloads++; }},
  sessionStorage: {setItem:(k,v)=>store.set(k,v), getItem:k=>store.get(k) ?? null, removeItem:k=>store.delete(k)},
  BroadcastChannel: class {
    constructor(){ channel = this; }
    postMessage(data){ messages.push(data); }
    close(){}
  },
  setTimeout(fn, ms){ return timer = {fn, ms}; },
  clearTimeout(ref){ if (timer === ref) timer = null; }
});
async function pair(id) {
  const auth = await import(source + '#' + id);
  globalThis.fetch = async () => ({ok:true, json:async () => ({
    csrf_token:'test-csrf', instance_id:'test-instance', created_at:stamp(0), expires_at:stamp(30)
  })});
  const ready = auth.ensurePaired();
  fields['pair-code'].value = 'test-pair';
  fields['pair-form'].onsubmit({preventDefault(){}});
  await ready;
  return auth;
}
const first = await pair(1);
const drafts = {panes:{lead:'unsent'}};
first.resumeDrafts(() => drafts);
assert.equal(timer.ms, 30*60000);
async function reply(method, path, minutes, status=200) {
  globalThis.fetch = async () => ({status, ok:status===200, headers:{
    get: key => key==='X-Tongtou-Session-Expires' ? stamp(minutes) : null
  }});
  await first.authFetch('/api/v1/' + path, {method});
}
await reply('GET', 'events', 60);
await reply('POST', 'pack', 90, 400);
assert.equal(timer.ms, 30*60000);
await reply('POST', 'stream', 45);
await reply('POST', 'workspace', 40);
assert.equal(timer.ms, 45*60000);
channel.onmessage({data:{expires:Date.parse(stamp(65))}});
channel.onmessage({data:{expires:Date.parse(stamp(721))}});
assert.equal(timer.ms, 65*60000);
timer.fn();
assert.equal(reloads, 1);
assert.ok(messages.includes('logout'));
assert.doesNotMatch(JSON.stringify([messages, ...store]), /test-(csrf|instance|pair)/);
await assert.rejects(first.authFetch('/api/v1/models'), {name:'AbortError'});
const next = await pair(2);
assert.deepEqual(next.resumeDrafts(() => null), drafts);
channel.onmessage({data:'logout'});
next.draftsRestored();
assert.equal(reloads, 2);
const retry = await pair(3);
assert.deepEqual(retry.resumeDrafts(() => null), drafts);
retry.draftsRestored();
assert.equal(store.size, 0);
process.stdout.write('ok');
`
