package main

import (
	"testing"
)

func TestSoloLineupConfirmation(t *testing.T) {
	models := []studioModel{}
	for _, s := range []struct{ name, provider string }{{"agy", "google"}, {"grok", "xai"}, {"codex", "openai"}, {"gemini", "google"}} {
		models = append(models, studioModel{Route: "cli:" + s.name, Name: s.name, Group: "cli", Provider: s.provider, Installed: true, installation: installation{Eligible: true, DiscoveryState: "available"}})
	}
	seats := []streamSeatReq{{Role: "lead", Route: "cli:agy", Model: "gemini-4-neon"}, {Role: "deputy_a", Route: "cli:grok", Model: "grok-4.7"}, {Role: "deputy_b", Route: "cli:codex", Model: "gpt-6.3-astra"}}
	check := func(mode string, n int, want bool) {
		t.Helper()
		v := lineupProvenanceRequest{Mode: mode, Permission: "read_only", Seats: seats[:n]}.preview(models)
		if v.Allowed != want {
			t.Fatalf("%s/%d %+v", mode, n, v)
		}
	}
	check("trio", 1, false)
	check("trio", 2, false)
	check("quad", 3, false)
	check("solo", 1, true)
	check("dual", 2, true)
	check("trio", 3, true)
	models[2].Eligible = false
	check("trio", 3, false)
	seats[2].Route = "cli:agy"
	seats[2].Model = seats[0].Model
	check("trio", 3, false)
	seats[2] = seats[1]
	check("trio", 3, false)
	if err := (&streamRequest{Mode: "solo", Seats: seats[:1], PeerSeats: seats[1:]}).validateRoster(); err == nil {
		t.Fatal("solo cannot attach a reviewer")
	}
}

func TestSoloDraftBrowser(t *testing.T) {
	runSeatBrowserModule(t, `
 import assert from 'node:assert/strict';
 Object.assign(globalThis,{location:{},history:{replaceState(){}},window:new EventTarget()});
 const {pickDefaults,canSubmitModel,applyLiveReply,mergeModelHealth}=await import('./pane_helpers.js');
 const {initialSeats,soloChoices,lineupCheck}=await import('./onboarding_steps.js');
 for(const routes of [[],['codex'],['grok'],['agy'],['grok','codex'],['agy','grok','codex']]){
   const models=routes.map(n=>({group:'cli',route:'cli:'+n,eligible:true,installed:true}));
   const cfg=pickDefaults(models);
   assert.deepEqual(Object.values(cfg).map(s=>s.route),['cli:agy','cli:grok','cli:codex','cli:agy-claude']);
   const seats=initialSeats(models,cfg,false,false);
   assert.equal(lineupCheck({seats,terminal:false},models).allowed,models.length===3);
   assert.deepEqual(soloChoices(models),models);
 }
 const m={group:'cli',route:'cli:codex',eligible:false,installed:true,installation_id:'new'};
 assert.ok(!canSubmitModel(m)&&!canSubmitModel(undefined));
 const old={...m,eligible:true,installation_id:'old',health_generation:8,ready:true};
 assert.equal(mergeModelHealth([old],[m])[0],m);
 applyLiveReply({models:[m],updateModels(){assert.fail()}},{...old,status:'done'},'stale');
 `)
}
