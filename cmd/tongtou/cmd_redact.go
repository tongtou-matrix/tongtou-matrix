package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const maxRedactBytes = 1 << 20

// runRedact reads stdin only when the caller explicitly requests it.
func runRedact(args []string) error {
	if isHelpArg(args) {
		fmt.Fprintln(os.Stdout, "usage: tongtou redact --file <path> | --stdin\nMask API keys, PEM blocks, tokens, and host paths from UTF-8 text (up to 1 MiB) and verify clean output.")
		return nil
	}
	fs := flag.NewFlagSet("redact", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	file := fs.String("file", "", "local input file")
	stdin := fs.Bool("stdin", false, "read standard input")
	if err := fs.Parse(args); err != nil || len(fs.Args()) != 0 {
		return errors.New("usage: tongtou redact --file <path> | --stdin")
	}
	if (*file == "") == !*stdin {
		return errors.New("choose exactly one of --file or --stdin")
	}
	raw, err := readRedactionInput(*file, *stdin)
	if err != nil {
		return err
	}
	clean := redact.RedactCrashText(string(raw))
	if err := redact.VerifyCleanPlainText(clean); err != nil {
		return errors.New("redaction verification failed")
	}
	_, err = fmt.Fprint(os.Stdout, clean)
	if err != nil {
		return errors.New("cannot write redacted output")
	}
	return nil
}

func readRedactionInput(file string, stdin bool) ([]byte, error) {
	var source io.Reader
	if stdin {
		source = os.Stdin
	} else {
		f, err := openRedactionFile(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		source = f
	}
	raw, err := io.ReadAll(io.LimitReader(source, maxRedactBytes+1))
	if err != nil || len(raw) > maxRedactBytes {
		return nil, errors.New("input exceeds 1 MiB or cannot be read")
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return nil, errors.New("input must be UTF-8 text")
	}
	return raw, nil
}

func openRedactionFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxRedactBytes {
		return nil, errors.New("input file is unavailable or exceeds 1 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("input file cannot be opened")
	}
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		f.Close()
		return nil, errors.New("input file changed during open")
	}
	return f, nil
}
