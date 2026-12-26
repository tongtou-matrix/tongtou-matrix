package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/web"
)

func runSeatBrowserModule(t *testing.T, script string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js unavailable")
	}
	// Load the bundled modules with ESM enabled even on Node 20.
	dir := t.TempDir()
	if err := os.CopyFS(dir, web.Assets); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"type":"module"}`), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", script)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("browser state: %v\n%s", err, out)
	}
}

func TestW4LiveReplyBrowserState(t *testing.T) {
	runSeatBrowserModule(t, `
		import assert from 'node:assert/strict';
		Object.assign(globalThis, { location: {}, history: {replaceState(){}}, window: new EventTarget() });
		const {applyLiveReply, mergeModelHealth, modelBadge} = await import('./pane_helpers.js');
		const route = 'cli:agy-claude';
		const snapshot = [
			{group:'cli', route, installed:true, health_state:'needs_auth', health_generation:2},
			{group:'cli', route:'cli:agy', installed:true},
			{group:'api', route:'api:test'}
		];
		const ctx = { models:snapshot, updateModels(next){ this.models = mergeModelHealth(this.models, next) } };
		const ev = {route, status:'done', health_generation:4};
		for (const patch of [{status:'error'}, {status:'stopped'}, {route:'api:test'},
			{health_generation:1}, {health_generation:undefined}]) {
			applyLiveReply(ctx, {...ev,...patch}, 'reply');
		}
		applyLiveReply(ctx, ev, '   ');
		assert.equal(ctx.models, snapshot);
		applyLiveReply(ctx, ev, 'reply');
		assert.equal(modelBadge(ctx.models[0]).mark, '●');
		assert.equal(ctx.models.filter(m => m.ready).length, 1);
		ctx.updateModels(snapshot.map(m => ({...m, label:'new', health_generation:3})));
		assert.equal(ctx.models[0].label, 'new');
		assert.equal(ctx.models[0].health_generation, 4);
		assert.equal(modelBadge(ctx.models[0]).state, 'ready');
		ctx.updateModels(snapshot.map(m => ({...m, health_generation:5})));
		applyLiveReply(ctx, ev, 'reply');
		assert.equal(modelBadge(ctx.models[0]).state, 'needs_auth');
	`)
}

func TestPendingSeatsBrowserReload(t *testing.T) {
	runSeatBrowserModule(t, `
		import assert from 'node:assert/strict';
		Object.assign(globalThis, {location:{}, history:{replaceState(){}}, window:new EventTarget()});
		const {restoreThreadSeats} = await import('./pane_helpers.js');
		const models = ['cli:codex','cli:agy','cli:grok','cli:claude'].map(route => ({route}));
		const seatConfig = {lead:{}, deputy_a:{}, deputy_b:{}, blade:{}};
		const synced = [];
		const paneUI = Object.fromEntries(Object.keys(seatConfig).map(r => [r,{syncControls(){synced.push(r)}}]));
		const thread = {
			turns:[{seats:[{role:'deputy_a',route:'cli:grok',model:'grok-4.7'},
				{role:'deputy_b',route:'cli:codex',model:'gpt-6.2-sol'}]}],
			pending_seats:{
				lead:{route:'cli:claude'},
				deputy_a:{route:'cli:grok', model:'grok-4.6',effort:'low'},
				blade:{route:'cli:claude',model:'sonnet'},
				unknown:{route:'cli:agy'}
			}
		};
		restoreThreadSeats(thread,{seatConfig,paneUI},{models});
		assert.deepEqual(synced,Object.keys(seatConfig));
		assert.deepEqual(seatConfig.deputy_a,thread.pending_seats.deputy_a);
		assert.equal(seatConfig.blade.model,'sonnet');
		assert.equal(seatConfig.deputy_b.model,'gpt-6.2-sol');
		assert.equal(seatConfig.lead.route,'cli:claude');
		thread.pending_lead = {route:'cli:agy',model:'gemini-4-carbon',effort:'medium'};
		restoreThreadSeats(thread,{seatConfig,paneUI},{models});
		assert.deepEqual(seatConfig.lead,thread.pending_lead);
	`)
}

func TestOnboardingVendorAndTerminalGuards(t *testing.T) {
	runSeatBrowserModule(t, `
		import assert from 'node:assert/strict';
		Object.assign(globalThis, {location:{}, history:{replaceState(){}}, window:new EventTarget()});
		const {lineupCheck,terminalCommand} = await import('./onboarding_steps.js');
		const models = ['agy','gemini','grok','codex','agy-claude','claude'].map(cli =>
			({route:'cli:'+cli, group:'cli', installed:true}));
		const lineup = (...routes) => routes.map((cli,i) =>
			({role:['lead','deputy_a','deputy_b'][i],route:'cli:'+cli}));
		const good = lineup('agy','grok','codex');
		assert.equal(lineupCheck({seats:good,terminal:true},models).allowed,true);
		const terminalOnly = lineup('gemini','grok','codex');
		assert.equal(lineupCheck({seats:terminalOnly,terminal:true},models).allowed,true);
		assert.equal(lineupCheck({seats:terminalOnly,terminal:false},models).allowed,false);
		assert.equal(terminalCommand(good),'tongtou trio --lead agy --deputy-a grok --deputy-b codex');
		assert.equal(terminalCommand(lineup('unknown','grok','codex')),'');
		for (const seats of [lineup('agy','gemini','codex'),lineup('agy-claude','grok','claude'),
			lineup('unknown','grok','codex'),lineup('agy','codex')]) {
			assert.equal(lineupCheck({seats,terminal:false},models).allowed,false);
		}
	`)
}
