package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const runUsage = `tongtou run --route ROUTE [--model OLLAMA_MODEL]
tongtou review --author ROUTE --reviewer ROUTE --reviewer ROUTE [--blade ROUTE]
  --prompt-file FILE or --stdin (stdin is preview-only)
  [--state-dir DIR] [--preview] [--allow-metered] [--transcript] [--seal] [--json]
Preview the sanitized prompt and type its one-use preview_id within 120 seconds.
Use --json for one JSON object per step. --transcript stores an encrypted copy.
Metered routes require explicit local rates in rates.json, e.g.
{"api:openai":{"prompt_micro_usd_per_1m":1000000,"completion_micro_usd_per_1m":2000000}}
These are example rates only. Local budget checks cannot limit provider charges.`

type runFlags struct {
	dir, file, route, model, author, blade    string
	reviewers                                 []string
	metered, preview, save, seal, stdin, json bool
}

func (f *runFlags) parse(mode string, args []string) error {
	fs := flag.NewFlagSet(mode, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&f.dir, "state-dir", "", "private state directory")
	fs.StringVar(&f.file, "prompt-file", "", "prompt file")
	fs.BoolVar(&f.stdin, "stdin", false, "read prompt from stdin")
	fs.BoolVar(&f.metered, "allow-metered", false, "enable priced API routes")
	fs.BoolVar(&f.save, "transcript", false, "store encrypted transcript")
	fs.BoolVar(&f.preview, "preview", false, "preview only")
	fs.BoolVar(&f.seal, "seal", false, "seal completed output")
	fs.BoolVar(&f.json, "json", false, "JSON output")
	if mode == "run" {
		fs.StringVar(&f.route, "route", "sim:offline", "route key")
		fs.StringVar(&f.model, "model", "", "Ollama model")
	} else {
		fs.StringVar(&f.author, "author", "", "author route")
		fs.Func("reviewer", "reviewer route", func(s string) error { f.reviewers = append(f.reviewers, s); return nil })
		fs.StringVar(&f.blade, "blade", "", "fourth seat route")
	}
	if fs.Parse(args) != nil || fs.NArg() != 0 || f.stdin == (f.file != "") || (f.seal && (f.preview || f.stdin)) {
		return errors.New(runUsage)
	}
	if mode == "review" && (f.author == "" || len(f.reviewers) != 2) {
		return errors.New(runUsage)
	}
	return nil
}

func readPrompt(path string) (string, error) {
	f := os.Stdin
	if path != "" {
		p, err := packArtifactPath(path, "")
		if err != nil {
			return "", errRunInvalid
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 256<<10 {
			return "", errRunInvalid
		}
		f, err = os.Open(p)
		if err != nil {
			return "", errRunInvalid
		}
		defer f.Close()
		opened, err := f.Stat()
		if err != nil || !os.SameFile(info, opened) {
			return "", errRunInvalid
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, 256<<10+1))
	if err != nil || len(data) > 256<<10 {
		return "", errRunInvalid
	}
	return string(data), nil
}

func (f runFlags) run(in runInput, s *runSession) error {
	card, err := s.preview(context.Background(), in)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	if !f.json {
		enc.SetIndent("", "  ")
	}
	if err = enc.Encode(card); err != nil {
		return err
	}
	if f.preview || f.stdin {
		return nil
	}
	fmt.Fprintln(os.Stderr, "Enter preview_id to confirm within 120 seconds:")
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 128)).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != card.ID {
		return errRunConflict
	}
	result, err := s.commit(context.Background(), card.ID, true, in)
	if err != nil {
		return err
	}
	if err = enc.Encode(result); err != nil {
		return err
	}
	if !result.Complete {
		return errors.New("incomplete run; no automatic retry")
	}
	if f.seal {
		pack, err := s.seal(result.ID)
		if err != nil {
			return errors.New("local seal failed")
		}
		return enc.Encode(pack)
	}
	return nil
}

func runCommand(mode string, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, runUsage)
		return nil
	}
	var f runFlags
	if err := f.parse(mode, args); err != nil {
		return err
	}
	prompt, err := readPrompt(f.file)
	if err != nil {
		return err
	}
	in := runInput{Prompt: prompt, Route: f.route, Model: f.model, Transcript: f.save}
	if mode == "review" {
		in.Seats = []runSeat{{Route: f.author}, {Route: f.reviewers[0]}, {Route: f.reviewers[1]}}
		if f.blade != "" {
			in.Seats = append(in.Seats, runSeat{Route: f.blade})
		}
	}
	state, err := openState(f.dir)
	if err != nil {
		return err
	}
	return f.run(in, newRunSession(state, f.metered))
}
