package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"github.com/tongtou-matrix/tongtou-matrix/internal/transcript"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

// The request ID belongs to the logical caller. Never use a transient process,
// stream or receipt ID to distinguish attempts at the same effect.
type b02Effect struct {
	Dir, Session, Entry, ID, Target string
	Payload                         any
}

type b02Result struct {
	Evidence string
	Verified bool
}

var errB02Duplicate = errors.New("command already recorded; no external call")

func b02CommandID(session, entry, id string) string {
	identity, _ := json.Marshal([3]string{session, entry, id})
	return "cmd-" + digestHex(identity)
}

func b02Intent(e b02Effect, infrastructure bool) (protocol.CommandIntent, error) {
	var c protocol.CommandIntent
	if e.Entry == "" || e.Target == "" || e.Payload == nil {
		return c, errors.New("incomplete dispatch identity")
	}
	raw, err := json.Marshal(e.Payload)
	if err != nil {
		return c, err
	}
	if e.Session == "" {
		e.Session = "local"
	}
	id := e.ID
	if id == "" {
		id = digestHex([]byte("payload\x00" + e.Target + "\x00" + string(raw)))
	}
	c = protocol.CommandIntent{
		SessionID: e.Session, TaskID: e.Entry, CommandID: b02CommandID(e.Session, e.Entry, id),
		Target: e.Target, Gen: 1, Infrastructure: infrastructure, Payload: string(raw),
	}
	_, err = c.RequestDigest()
	return c, err
}

const b02Folder = "dispatch-wal"

func b02Directory(dir string, create bool) (string, error) {
	if dir == "" {
		var err error
		dir, err = resolveStateDir("")
		if err != nil {
			return "", err
		}
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "", errState
	}
	if create {
		if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
			if err = brand.EnsureProtectedLeaf(dir); err != nil {
				return "", err
			}
		}
	}
	root := filepath.Join(dir, b02Folder)
	if create {
		if err := brand.EnsureProtectedLeaf(root); err != nil {
			return "", err
		}
		if err := brand.EnsureProtectedLeaf(filepath.Join(root, "transcript")); err != nil {
			return "", err
		}
		return root, nil
	}
	if _, err := os.Lstat(root); err != nil {
		return "", err
	}
	return root, brand.VerifyProtectedLeafReadOnly(root)
}

// Use the existing platform private-key storage in a separate directory.
// An existing recovery journal must never trigger implicit key rotation.
func b02Key(root string) ([]byte, error) {
	if _, err := os.Lstat(filepath.Join(root, "transcript.key")); errors.Is(err, os.ErrNotExist) {
		files, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, f := range files {
			if strings.Contains(f.Name(), ".wal") {
				if _, err := os.Lstat(filepath.Join(root, "transcript.key")); err != nil {
					return nil, errCipher
				}
				break
			}
		}
	}
	key, err := stateKey(root)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("tongtou.dispatch.wal.v2"))
	return mac.Sum(nil), nil
}

func b02Path(root, session string) string {
	return filepath.Join(root, digestHex([]byte(session))+".wal")
}

func b02Open(dir, session string) (*transcript.RecoveryWAL, error) {
	root, err := b02Directory(dir, true)
	if err != nil {
		return nil, err
	}
	key, err := b02Key(root)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	return transcript.OpenRecoveryWAL(b02Path(root, session), key)
}

// A transport acknowledgement carries no provider result.
func b02Answer(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "ack", "queued", "sent", "delivered", "submitted":
		return false
	}
	return true
}

func b02Receipt(id, digest, evidence string) protocol.ResultReceipt {
	return protocol.ResultReceipt{CommandID: id, RequestDigest: digest,
		Result: evidence, ResultDigest: digestHex([]byte(evidence)), Verified: b02Answer(evidence)}
}

func b02Dispatch(e b02Effect, call func() (b02Result, error)) error {
	return b02Execute(e, false, call)
}

// Only an explicit infrastructure request can consume the one durable
// retry. No background scan can invoke this function.
func b02Infrastructure(e b02Effect, call func() (b02Result, error)) error {
	return b02Execute(e, true, call)
}

func b02Execute(e b02Effect, infra bool, call func() (b02Result, error)) error {
	if call == nil {
		return errors.New("missing dispatch callback")
	}
	c, err := b02Intent(e, infra)
	if err != nil {
		return err
	}
	w, err := b02Open(e.Dir, c.SessionID)
	if err != nil {
		return err
	}
	defer w.Close()
	called, submitted := false, false
	dispatch := func(in protocol.CommandIntent) (protocol.ResultReceipt, error) {
		called = true
		result, err := call()
		if err != nil {
			return protocol.ResultReceipt{}, err
		}
		if !result.Verified {
			submitted = true
			return protocol.ResultReceipt{}, transcript.ErrTransportOnly
		}
		digest, err := in.RequestDigest()
		return b02Receipt(in.CommandID, digest, result.Evidence), err
	}
	state, err := w.ExecuteCommand(c, dispatch)
	if infra && err == nil && !called && !state.QueueHalted && !state.RetryUsed && state.Phase == protocol.PhaseIntentRecorded {
		state, err = w.RetryInfrastructure(c, dispatch)
	}
	if err != nil {
		return fmt.Errorf("command_id=%s: %w", c.CommandID, err)
	}
	if !called {
		return fmt.Errorf("%w: command_id=%s phase=%s halted=%t", errB02Duplicate, c.CommandID, state.Phase, state.QueueHalted)
	}
	if !submitted && state.Phase != protocol.PhaseReceiptSealed {
		return transcript.ErrResultUnknown
	}
	return nil
}

func b02Late(e b02Effect, evidence string) error {
	c, err := b02Intent(e, false)
	if err != nil {
		return err
	}
	w, err := b02Open(e.Dir, c.SessionID)
	if err != nil {
		return err
	}
	defer w.Close()
	d, err := c.RequestDigest()
	if err != nil {
		return err
	}
	return w.AppendLateEvidence(c, b02Receipt(c.CommandID, d, evidence))
}
