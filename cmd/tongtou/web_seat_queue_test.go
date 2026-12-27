package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestWebSeatQueueClearEpoch(t *testing.T) {
	app := parityApp(t, testStateDir(t))
	calls := 0
	app.execSeatHook = func(_ context.Context, _ seatExecSpec, emit deltaFunc) error {
		calls++
		emit("ok", false)
		return nil
	}
	const before = `{"thread_id":"th-queue","mode":"solo","prompt":"first","seats":[{"role":"lead","route":"sim:offline"}]}`
	first := postJSON(app.serveStream, "/api/v1/stream", before)
	if first.Code != http.StatusOK || !strings.Contains(first.Body.String(), `"clear_seq":{}`) {
		t.Fatalf("initial stream: %d %s", first.Code, first.Body)
	}
	clear := postJSON(app.serveThreadClearSeat, "/api/v1/threads/clear-seat", `{"thread_id":"th-queue","role":"lead"}`)
	if clear.Code != http.StatusOK {
		t.Fatalf("clear: %d %s", clear.Code, clear.Body)
	}
	if got := app.studio.listThreads()[0].SeatStates["lead"]; got != "" {
		t.Fatalf("cleared seat inherited old status %q", got)
	}
	const queued = `{"thread_id":"th-queue","mode":"solo","command_id":"follow-up","prompt":"next","seats":[{"role":"lead","route":"sim:offline"}],"expected_clear_epoch":`
	for _, epoch := range []string{"0", "2"} {
		stale := postJSON(app.serveStream, "/api/v1/stream", queued+epoch+"}")
		if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "seat clear epoch changed") || calls != 1 {
			t.Fatalf("wrong epoch %s: %d %s calls=%d", epoch, stale.Code, stale.Body, calls)
		}
	}
	next := postJSON(app.serveStream, "/api/v1/stream", queued+"1}")
	if next.Code != http.StatusOK || !strings.Contains(next.Body.String(), `"clear_seq":{"lead":1}`) || calls != 2 {
		t.Fatalf("matching epoch: %d %s calls=%d", next.Code, next.Body, calls)
	}
	if got := app.studio.listThreads()[0].SeatStates["lead"]; got != "done" {
		t.Fatalf("new turn status %q", got)
	}
}

func TestWebSeatQueueTerminalDispatch(t *testing.T) {
	runSeatBrowserModule(t, `
		import assert from 'node:assert/strict';
		import {webcrypto} from 'node:crypto';
		globalThis.crypto ??= webcrypto;
		let paused;
		class Node extends EventTarget {
			dataset = {};
			classList = {toggle(name,on){ if (name === 'is-paused') paused = on }};
			append(){} prepend(){} replaceChildren(){} setAttribute(){}
		}
		const make = () => new Node();
		const document = {createElement:make,createElementNS:make,createTextNode:make,documentElement:{lang:'en'}};
		Object.assign(globalThis, {document,Node,location:{},history:{replaceState(){}},window:new EventTarget()});
		const {installSeatQueue} = await import('./seat_queue.js');
		const input = make();
		const ui = {paneInput:input,paneFoot:make(),paneSendBtn:make(),pendingQueue:[]};
		const sent = [];
		const state = {paneAttachments:{lead:[]},threadGeneration:1,currentThreadId:'th-active',permission:'read_only'};
		const runner = {startStream(text,seats,mode,opts){sent.push({text,opts})}};
		const queue = installSeatQueue('lead',ui,{
			ctx:{},state,filePicker:{renderPaneAttachChips(){}},getStreamRunner:()=>runner,
			seatPayloadForRoles:()=>[{role:'lead',route:'cli:codex',effort:'high'}]
		},()=>{input.value=''});
		const turn = () => ({epochs:{lead:3},snapshot:{clear_seq:{lead:3}}});
		const submit = async text => { input.value=text; await queue.submit() };
		const first = turn();
		queue.begin(first);
		await submit('one'); await submit('two');
		input.value = 'draft';
		queue.finish(turn(),true);
		assert.equal(sent.length,0);
		queue.finish(first,true);
		queue.finish(first,true);
		assert.deepEqual(sent.map(x=>x.text),['one']);
		assert.equal(sent[0].opts.expectedClearEpoch,3);
		assert.ok(sent[0].opts.commandId);
		assert.equal(input.value,'draft');
		const second = turn();
		queue.begin(second);
		queue.finish(second,false);
		assert.equal(ui.pendingQueue.length,1);
		assert.equal(sent.length,1);
		queue.discard();
		const stale = turn();
		queue.begin(stale);
		await submit('stale');
		stale.snapshot.clear_seq.lead++;
		queue.finish(stale,true);
		assert.equal(ui.pendingQueue.length,0);
		assert.equal(sent.length,1);

		for (const [queued,current] of [[false,true],[true,false],[false,false],[true,true]]) {
			const active = turn();
			const before = sent.length;
			state.pureCollab = queued;
			queue.begin(active);
			await submit('follow-up');
			state.pureCollab = current;
			queue.finish(active,true);
			assert.equal(paused,queued !== current);
			if (queued !== current) {
				assert.equal(sent.length,before);
				assert.equal(ui.pendingQueue[0].txt,'follow-up');
			} else {
				assert.equal(sent.length,before + 1);
				assert.equal(sent[before].opts.pureCollab,queued);
				assert.equal(ui.pendingQueue.length,0);
			}
			queue.discard();
		}
	`)
}
