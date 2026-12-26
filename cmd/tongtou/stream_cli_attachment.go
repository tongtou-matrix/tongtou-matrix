package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"
)

// Reserve room for flags and worst-case command-line quoting on Windows.
// Unix also has a per-argument bound, independently of the environment size.
func cliPromptLimit(platform string) int {
	if platform == "windows" {
		return 12 << 10
	}
	return 64 << 10
}

// Use the complete invocation text, including history and role instructions.
// A handoff owns its pinned directory through settlement. Other invocations
// hold their own root until the CLI exits, even on launch failure.
func prepareCLIPrompt(spec seatExecSpec) (string, func() error, error) {
	prompt := buildCLIFullPrompt(spec)
	limit := cliPromptLimit(runtime.GOOS)
	if len(prompt) <= limit && !strings.ContainsRune(prompt, 0) {
		return prompt, nil, nil
	}
	if !utf8.ValidString(prompt) || verifyBytesWithRedactFinal([]byte(prompt)) != nil {
		return "", nil, evidenceGapErr("invalid or unverified CLI attachment")
	}
	root := spec.losslessRoot
	if root == nil {
		var err error
		root, err = openLosslessRoot(spec.stateDir)
		if err != nil {
			return "", nil, err
		}
	}
	finish := func() error {
		err := verifyLosslessRoot(root)
		if spec.losslessRoot == nil {
			err = errors.Join(err, root.Close())
		}
		return err
	}
	ref, err := cliAttachmentReference(root, prompt, limit)
	if err != nil {
		return "", nil, errors.Join(err, finish())
	}
	return ref, finish, nil
}

func cliAttachmentReference(root *os.Root, prompt string, limit int) (string, error) {
	if err := verifyLosslessRoot(root); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Read the following private prompt files in order without modifying them. Verify byte counts and SHA-256 before using their exact concatenation as this turn's instructions. If inaccessible, incomplete or mismatched, stop with ERR_EVIDENCE_GAP. Total bytes=%d sha256=%s\n", len(prompt), digestHex([]byte(prompt)))
	// Each individual attachment remains bounded even when several fields
	// together exceed the per-item limit. Never split a UTF-8 code point.
	for len(prompt) > 0 {
		n := min(len(prompt), maxLosslessSpillBytes)
		for n < len(prompt) && !utf8.RuneStart(prompt[n]) {
			n--
		}
		spill, err := spillIntoRoot(root, []byte(prompt[:n]))
		if err != nil {
			return "", evidenceGapErr("private CLI attachment could not be verified")
		}
		name := filepath.Join(root.Name(), filepath.Base(spill.RelPath))
		fmt.Fprintf(&b, "file=%q bytes=%d sha256=%s\n", name, n, spill.OriginalSHA256)
		if b.Len() > limit {
			return "", evidenceGapErr("CLI attachment reference exceeds argument limit")
		}
		prompt = prompt[n:]
	}
	if err := verifyLosslessRoot(root); err != nil {
		return "", err
	}
	return b.String(), nil
}
