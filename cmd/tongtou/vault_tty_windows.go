//go:build windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

func isTerminalFD(fd int) bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(fd), &mode) == nil
}

// ReadPassphraseFromTTY reads a passphrase with Windows Console ECHO disabled
// and restores console mode on exit (Plan V3.6 §3.3, B9 / F1-13).
func ReadPassphraseFromTTY(prompt string) (string, error) {
	h := windows.Handle(os.Stdin.Fd())
	var orig uint32
	if err := windows.GetConsoleMode(h, &orig); err != nil {
		return "", errors.New("stdin is not an interactive console; pass --passphrase-fd N in non-interactive mode")
	}
	if prompt != "" {
		_, _ = fmt.Fprint(os.Stderr, prompt)
	}
	noEcho := orig &^ windows.ENABLE_ECHO_INPUT
	if err := windows.SetConsoleMode(h, noEcho); err != nil {
		return "", fmt.Errorf("disable console echo: %w", err)
	}
	defer func() {
		_ = windows.SetConsoleMode(h, orig)
		if prompt != "" {
			_, _ = fmt.Fprintln(os.Stderr)
		}
	}()
	limited := io.LimitReader(os.Stdin, vaultMaxPassphraseLen+2)
	line, rErr := bufio.NewReader(limited).ReadString('\n')
	if rErr != nil && !errors.Is(rErr, io.EOF) {
		return "", rErr
	}
	pass := strings.TrimRight(line, "\r\n")
	if len(pass) > vaultMaxPassphraseLen {
		return "", errors.New("passphrase exceeds maximum length")
	}
	if pass == "" {
		return "", errors.New("empty passphrase")
	}
	return pass, nil
}
