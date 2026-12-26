package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/web"
)

func TestW4LiveReplyBrowserState(t *testing.T) {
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
	cmd := exec.CommandContext(t.Context(), node, "--input-type=module", "-e", `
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
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("live reply browser state: %v\n%s", err, out)
	}
}
