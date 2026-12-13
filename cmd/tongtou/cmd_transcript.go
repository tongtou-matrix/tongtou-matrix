package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func runTranscript(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, transcriptUsage+"\nInspect, export redacted JSONL, or two-step purge 0600 AEAD encrypted session transcripts.")
		return nil
	}
	if len(args) == 0 {
		return errors.New(transcriptUsage)
	}
	switch args[0] {
	case "status", "export", "purge-preview", "purge":
		return persistentTranscript(args[0], args[1:])
	default:
		return transcriptDemo(args)
	}
}

const transcriptUsage = "usage: tongtou transcript status|export|purge-preview|purge [--session ID | --all] [--scope-digest HEX --confirm] [--state-dir DIR] [--json] or transcript --demo"

func persistentTranscript(action string, args []string) error {
	fs := flag.NewFlagSet("transcript", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var in historyRequest
	fs.StringVar(&in.SessionID, "session", "", "session ID")
	fs.BoolVar(&in.All, "all", false, "all sessions")
	fs.StringVar(&in.ScopeDigest, "scope-digest", "", "digest from purge-preview")
	fs.BoolVar(&in.Confirm, "confirm", false, "confirm purge")
	dir := fs.String("state-dir", "", "state directory")
	asJSON := fs.Bool("json", false, "compact JSON")
	if fs.Parse(args) != nil || fs.NArg() != 0 || !in.valid(action) {
		return errors.New(transcriptUsage)
	}
	s, err := openState(*dir)
	if err != nil {
		return err
	}
	result, err := s.historyAction(action, in)
	if err != nil {
		return errors.New("transcript action failed; check session, scope and confirmation")
	}
	enc := json.NewEncoder(os.Stdout)
	if !*asJSON {
		enc.SetIndent("", "  ")
	}
	return enc.Encode(result)
}

func transcriptDemo(args []string) error {
	fs := flag.NewFlagSet("transcript", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	demo := fs.Bool("demo", false, "run synthetic transcript demo")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 || !*demo {
		return errors.New("usage: tongtou transcript --demo [--json]")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return errors.New("cannot locate private transcript parent")
	}
	stateDir, err := os.MkdirTemp(home, ".tongtou-transcript-*")
	if err != nil {
		return errors.New("cannot create temporary transcript state")
	}
	defer os.RemoveAll(stateDir)
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return errors.New("cannot generate transcript encryption key")
	}
	defer clearBytes(key)
	cipher, err := transcript.NewAEADCipher(key)
	if err != nil {
		return errors.New("cannot initialize AEAD cipher")
	}
	store, err := transcript.NewStore(transcript.Options{StateDir: stateDir, Cipher: cipher})
	if err != nil {
		return errors.New("cannot initialize transcript store")
	}
	turn, err := store.BeginTurn(transcript.ModeFull)
	if err != nil {
		return errors.New("cannot start transcript turn")
	}
	appendResult, err := store.Append(turn, transcript.AppendInput{
		SessionID: "synthetic-demo", RawInput: "Objective: demonstrate offline encryption",
		RawOutput: "Decision: export a redacted local summary", DeclaredDataClass: protocol.DataClassP0,
	})
	if err != nil || !appendResult.Persisted {
		return errors.New("encrypted transcript write failed")
	}
	exportPath, err := store.Export("synthetic-demo", "demo.jsonl")
	if err != nil {
		return errors.New("redacted transcript export failed")
	}
	exported, err := os.ReadFile(exportPath)
	if err != nil || redact.VerifyCleanFinalBytes(exported) != nil {
		return errors.New("redacted transcript export did not verify")
	}
	records, err := store.Show("synthetic-demo")
	if err != nil || len(records) != 1 || !records[0].Encrypted {
		return errors.New("transcript AEAD readback failed")
	}
	result := struct {
		Encrypted      bool `json:"encrypted"`
		RedactedExport bool `json:"redacted_export"`
		Records        int  `json:"records"`
		TemporaryOnly  bool `json:"temporary_only"`
	}{true, true, len(records), true}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	_, err = fmt.Fprintf(os.Stdout, "Transcript: %d AEAD encrypted record; redacted export verified; temporary state removed on exit.\n", result.Records)
	return err
}

func clearBytes(data []byte) {
	for i := range data {
		data[i] = 0
	}
}
