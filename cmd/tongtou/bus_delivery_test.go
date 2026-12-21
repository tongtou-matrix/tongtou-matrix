package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mixedReport() string {
	const line = "本次复核：preserve the original bytes.\r\n"
	const tail = "最终验收清单 / END CHECKLIST\r\n \t  "
	n := 41322 - len(tail)
	return strings.Repeat(line, n/len(line)) + strings.Repeat("x", n%len(line)) + tail
}

// Each invocation starts with an independent address space and no cached body.
func TestDeliveryChild(t *testing.T) {
	if len(os.Args) < 4 || os.Args[1] != "-test.run=^TestDeliveryChild$" || os.Args[2] != "--" {
		return
	}
	args := os.Args[3:]
	var err error
	switch args[0] {
	case "blade":
		mockAGYLogin(t)
		bladeLookPath = func(name string) (string, error) { return name, nil }
		bladeStreamRunner = func(_ context.Context, _ string, _ seatExecSpec, emit deltaFunc) error {
			emit(mixedReport(), false)
			return nil
		}
		err = runBlade(append(args[1:], "--via", "agy", "--prompt", "review", "--json"))
	case "send":
		err = runBus(append(args, "--from", "reviewer", "--to", "lead", "--kind", "critique", "--body", mixedReport()))
	default:
		err = runBus(args)
	}
	if err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestLosslessCrossProcessDelivery(t *testing.T) {
	for _, producer := range []string{"send", "blade"} {
		t.Run(producer, func(t *testing.T) {
			state := testStateDir(t)
			invoke := func(action string, opts ...string) string {
				t.Helper()
				args := []string{"-test.run=^TestDeliveryChild$", "--", action, "--state-dir", state, "--session", "delivery"}
				cmd := exec.CommandContext(t.Context(), os.Args[0], append(args, opts...)...)
				cmd.Env = append(os.Environ(), "GORACE=atexit_sleep_ms=0", "TONGTOU_BUS_SESSION=")
				raw, err := cmd.Output()
				if err != nil {
					if exit, ok := err.(*exec.ExitError); ok {
						t.Log(string(exit.Stderr))
					}
					t.Fatalf("%s: %v", action, err)
				}
				return string(raw)
			}
			invoke(producer)
			body := mixedReport()
			for _, action := range []string{"read", "wait"} {
				args := []string{"--for", "lead"}
				if action == "wait" {
					args = append(args, "--timeout", "1s", "--cursor", "text")
				}
				text := invoke(action, args...)
				_, got, ok := strings.Cut(text, ": ")
				if !ok || got != body+"\n" {
					t.Fatalf("%s text: %d bytes", action, len(got))
				}
				if action == "wait" {
					args[len(args)-1] = "json"
				}
				raw := invoke(action, append(args, "--json")...)
				var result struct{ Messages []busRecordWire }
				if json.Unmarshal([]byte(raw), &result) != nil || len(result.Messages) != 1 {
					t.Fatal("invalid delivery")
				}
				m := result.Messages[0]
				if m.PayloadBody != body || m.PayloadBytes != 41322 || m.PayloadSHA256 != digestHex([]byte(body)) || m.Envelope.ArtifactSHA256 != m.PayloadSHA256 {
					t.Fatal("delivery mismatch")
				}
			}
			for _, name := range []string{"text", "json"} {
				seq, ok, err := readBusCursor(filepath.Join(state, "bus", "delivery.cursor."+name))
				if err != nil || !ok || seq != 1 {
					t.Fatal("cursor", name, seq, err)
				}
			}
		})
	}
}

func TestWaitFailureDoesNotConsumeAttachment(t *testing.T) {
	dir := testStateDir(t)
	if err := runBusSend([]string{"--state-dir", dir, "--session", "waiter", "--from", "reviewer", "--to", "lead", "--allow-seats", "lead", "--body", mixedReport()}); err != nil {
		t.Fatal(err)
	}
	args := []string{"--state-dir", dir, "--session", "waiter", "--timeout", "1s", "--cursor", "once"}
	if err := runBusWait(append(args, "--for", "*")); !errors.Is(err, errEvidenceGap) {
		t.Fatal(err)
	}
	cursor := filepath.Join(dir, "bus", "waiter.cursor.once")
	if _, ok, err := readBusCursor(cursor); ok || err != nil {
		t.Fatal("unverified body consumed", err)
	}
	code, out, diag := captureRun(t, append([]string{"bus", "wait"}, append(args, "--for", "lead", "--require-from", "reviewer", "--kind", "proposal")...)...)
	if code != 0 || !strings.HasSuffix(out, mixedReport()+"\n") {
		t.Fatal(code, diag)
	}
}
