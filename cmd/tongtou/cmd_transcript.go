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

// runTranscript demonstrates AEAD protected, local-only transcript storage.
func runTranscript(args []string) error {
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
