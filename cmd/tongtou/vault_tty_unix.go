//go:build !windows

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

func isTerminalFD(fd int) bool {
	_, err := getTermios(fd)
	return err == nil
}

// ReadPassphraseFromTTY reads a passphrase with terminal ECHO disabled and
// restores terminal state on exit (Plan V3.6 §3.3, B9 / F1-13).
func ReadPassphraseFromTTY(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	orig, err := getTermios(fd)
	if err != nil {
		return "", errors.New("stdin is not an interactive TTY; pass --passphrase-fd N in non-interactive mode")
	}
	if prompt != "" {
		_, _ = fmt.Fprint(os.Stderr, prompt)
	}
	noEcho := *orig
	noEcho.Lflag &^= unix.ECHO
	if err := setTermios(fd, &noEcho); err != nil {
		return "", fmt.Errorf("disable TTY echo: %w", err)
	}
	defer func() {
		_ = setTermios(fd, orig)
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
