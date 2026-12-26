package protocol

import (
	"strings"
	"testing"
)

func TestRequestDigestV1(t *testing.T) {
	c := CommandIntent{SessionID: "s", TaskID: "t", CommandID: "cmd", Gen: 1, Target: "seat", Payload: "a\r\n\xff"}
	want, err := c.RequestDigest()
	if err != nil || want != "76eb79df058a4ff31ec2468fe74cf1eb5e9c2fb83f144868de9c57e280f571ed" {
		t.Fatalf("digest changed: %q %v", want, err)
	}
	for name, change := range map[string]func(*CommandIntent){
		"session":      func(v *CommandIntent) { v.SessionID += "1" },
		"task":         func(v *CommandIntent) { v.TaskID += "1" },
		"command":      func(v *CommandIntent) { v.CommandID += "1" },
		"gen":          func(v *CommandIntent) { v.Gen++ },
		"epoch":        func(v *CommandIntent) { v.ClearEpoch++ },
		"target":       func(v *CommandIntent) { v.Target += "|task=x" },
		"fp":           func(v *CommandIntent) { v.WorktreeFingerprint = "fp" },
		"class":        func(v *CommandIntent) { v.Infrastructure = true },
		"line endings": func(v *CommandIntent) { v.Payload = "a\n\xff" },
		"bytes":        func(v *CommandIntent) { v.Payload = "a\r\n\xfe" },
		"suffix":       func(v *CommandIntent) { v.Payload += strings.Repeat("x", 32<<10) + "\n" },
	} {
		other := c
		change(&other)
		if got, err := other.RequestDigest(); err != nil || got == want {
			t.Errorf("%s not bound: %v", name, err)
		}
	}
	for _, change := range []func(*CommandIntent){
		func(v *CommandIntent) { v.Gen = 0 },
		func(v *CommandIntent) { v.WorktreeFingerprint = "\xff" },
		func(v *CommandIntent) { v.Payload = "" },
	} {
		other := c
		change(&other)
		if _, err := other.RequestDigest(); err == nil {
			t.Error("accepted incomplete request")
		}
	}
	for _, bad := range []string{"", " ", "bad\x00", "\xff"} {
		c.CommandID = bad
		if _, err := c.RequestDigest(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestResultReceiptRequiresExplicitMatchingVerdict(t *testing.T) {
	d := digestBytes("request")
	r := ResultReceipt{CommandID: "cmd", RequestDigest: d, Result: "ACK", ResultDigest: digestBytes("ACK")}
	if r.Validate("cmd", d) == nil {
		t.Fatal("transport ACK accepted")
	}
	r.Result, r.ResultDigest, r.Verified = "result", digestBytes("result"), true
	if err := r.Validate("cmd", d); err != nil {
		t.Fatal(err)
	}
	if r.Validate("cmd", digestBytes("another")) == nil || r.Validate("another", d) == nil {
		t.Fatal("receipt rebound")
	}
	r.Result = ""
	if r.Validate("cmd", d) == nil {
		t.Fatal("missing evidence")
	}
}
