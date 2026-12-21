package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/adapter"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestRunCLIConfirm(t *testing.T) {
	dir := testStateDir(t)
	prompt := filepath.Join(dir, "brief.txt")
	packWrite(t, prompt, []byte("review this brief"))
	for _, cmd := range [][]string{
		{"run", "--route", "sim:offline"},
		{"review", "--author", "sim:offline", "--reviewer", "sim:offline", "--reviewer", "sim:offline"},
	} {
		args := append(cmd, "--prompt-file", prompt, "--state-dir", dir, "--json")
		cliConfirm(t, args)
	}
}

func cliConfirm(t *testing.T, args []string) {
	t.Helper()
	ir, iw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer ir.Close()
	defer iw.Close()
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer or.Close()
	defer ow.Close()
	oldIn, oldOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = ir, ow
	defer func() { os.Stdin, os.Stdout = oldIn, oldOut }()
	done := make(chan int, 1)
	go func() {
		code := run(args)
		ow.Close()
		done <- code
	}()
	d := json.NewDecoder(or)
	var card runPreview
	if err := d.Decode(&card); err != nil || card.ID == "" {
		iw.Close()
		t.Fatalf("missing preview: %v, exit %d", err, <-done)
	}
	_, writeErr := io.WriteString(iw, card.ID+"\n")
	iw.Close()
	var result runResult
	decodeErr := d.Decode(&result)
	if code := <-done; writeErr != nil || decodeErr != nil || code != 0 || !result.Complete || len(result.Seats) != len(card.Plans) {
		t.Fatalf("CLI confirm: %v %v exit %d", writeErr, decodeErr, code)
	}
}

func TestRunNoVersionExecution(t *testing.T) {
	dir := testStateDir(t)
	t.Setenv("PATH", dir)
	marker := filepath.Join(dir, "executed")
	exe := filepath.Join(dir, "claude")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n: > \""+marker+"\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if candidateVersion(exe) != "unverified" {
		t.Fatal("candidate verification is forbidden")
	}
	if code, _, diag := captureRun(t, "seats", "--check-version"); code != 1 || !strings.Contains(diag, "disabled") {
		t.Fatal("check version flag should be disabled")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("executed a candidate")
	}
}

func TestRunOllamaModel(t *testing.T) {
	a := runApp(t, false)
	meshHandlerTransport(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ollamaFixture(t, w, r, "llama3:8b", 32768)
	}))
	sent := make(chan protocol.Envelope, 1)
	a.runs.factory = func(p runPlan) (adapter.SeatAdapter, error) {
		seat, err := makeRunAdapter(p)
		if err != nil {
			return nil, err
		}
		c, err := seat.Capabilities(t.Context())
		if err != nil || c.RequiresNetwork || c.AuthBinding != adapter.AuthNone || c.BillingMode != adapter.BillingZeroLocal ||
			c.Destination != "http://127.0.0.1:11434/v1/chat/completions" || p.Model != "llama3:8b" {
			t.Fatal("unexpected local binding")
		}
		return testRunSeat{seat, sent, true}, nil
	}
	in := runInput{Prompt: "Review", Route: "local:ollama", Model: "llama3:8b"}
	card := runCard(t, a, in)
	body := runPost(t, a, "commit", commitRequest{in, card.ID, true}, 200)
	var result runResult
	if json.Unmarshal([]byte(body), &result) != nil || !result.Complete || len(sent) != 1 || (<-sent).Summary != in.Prompt || result.Seats[0].Spent != 0 {
		t.Fatalf("invalid local response: %s", body)
	}
}
