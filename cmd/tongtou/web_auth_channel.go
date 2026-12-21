package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
)

var errPairChannel = errors.New("pairing_channel_required: use an interactive terminal or --pair-fd with a private pipe")

func (g *webAuth) startPairing(fd int) error {
	if fd != -1 {
		if !privatePairPipe(fd) {
			return errPairChannel
		}
		out := os.NewFile(uintptr(fd), "pairing pipe")
		if out == nil {
			return errPairChannel
		}
		defer out.Close()
		code, err := g.issuePair()
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintln(out, code); err != nil {
			return errPairChannel
		}
		return nil
	}
	if !interactiveTerminal(os.Stdin) || !interactiveTerminal(os.Stderr) {
		return errPairChannel
	}
	printCode := func() error {
		code, err := g.issuePair()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(os.Stderr, "Pairing code (90s): %s\nType pair and press Enter for another code.\n", code)
		return err
	}
	if err := printCode(); err != nil {
		return err
	}
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			if scanner.Text() == "pair" && printCode() != nil {
				fmt.Fprintln(os.Stderr, "Pairing unavailable.")
				return
			}
		}
	}()
	return nil
}
