package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const bladeSeatReceiptType = "blade_seat_receipt"

type bladeSeatReceipt struct {
	effortReceipt
	Type       string    `json:"type"`
	Session    string    `json:"session"`
	Role       string    `json:"role"`
	CLI        string    `json:"cli"`
	Provider   string    `json:"provider"`
	Via        string    `json:"via"`
	Model      string    `json:"model"`
	TaskID     string    `json:"task_id,omitempty"`
	TaskIDs    []string  `json:"task_ids,omitempty"`
	RecordedAt time.Time `json:"recorded_at"`
}

func bladeReceiptDir(stateDirOverride string) (string, error) {
	sdir, err := resolveStateDir(stateDirOverride)
	if err != nil {
		return "", err
	}
	return filepath.Join(sdir, "blade-receipts"), nil
}

func parseValidatedBladeReceipt(raw []byte, expectedSession string) (bladeSeatReceipt, error) {
	var rec bladeSeatReceipt
	if err := json.Unmarshal(raw, &rec); err != nil {
		return bladeSeatReceipt{}, fmt.Errorf("corrupt blade seat receipt: %w", err)
	}
	if rec.Type != bladeSeatReceiptType || rec.Session != expectedSession ||
		!strings.EqualFold(strings.TrimSpace(rec.Role), "blade") || strings.TrimSpace(rec.Provider) == "" {
		return bladeSeatReceipt{}, errors.New("invalid blade seat receipt metadata")
	}
	return rec, nil
}

func saveBladeSeatReceipt(stateDirOverride string, rec bladeSeatReceipt) error {
	if !validTrioSessionRe.MatchString(rec.Session) || strings.TrimSpace(rec.Provider) == "" {
		return errors.New("invalid blade seat receipt metadata")
	}
	dir, err := bladeReceiptDir(stateDirOverride)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	unlock, err := acquireFileLock(filepath.Join(dir, rec.Session+".lock"), 5*time.Second)
	if err != nil {
		return err
	}
	defer unlock()

	receiptPath := filepath.Join(dir, rec.Session+".json")
	rec.Type = bladeSeatReceiptType
	rec.Role = "blade"
	rec.Provider = strings.ToLower(strings.TrimSpace(rec.Provider))
	rec.TaskID = strings.TrimSpace(rec.TaskID)

	var taskIDs []string
	if existingRaw, rerr := os.ReadFile(receiptPath); rerr == nil {
		prev, verr := parseValidatedBladeReceipt(existingRaw, rec.Session)
		if verr != nil {
			return fmt.Errorf("refusing to overwrite non-blade receipt at %s: %w", receiptPath, verr)
		}
		if strings.EqualFold(prev.Provider, rec.Provider) {
			for _, id := range append([]string{prev.TaskID}, prev.TaskIDs...) {
				if t := strings.TrimSpace(id); t != "" && !slices.Contains(taskIDs, t) {
					taskIDs = append(taskIDs, t)
				}
			}
		}
	} else if !errors.Is(rerr, os.ErrNotExist) {
		return rerr
	}
	if rec.TaskID != "" && !slices.Contains(taskIDs, rec.TaskID) {
		taskIDs = append(taskIDs, rec.TaskID)
	}
	rec.TaskIDs = taskIDs
	rec.RecordedAt = time.Now().UTC()
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicFile(receiptPath, append(raw, '\n'))
}

func loadBladeSeatReceipt(stateDirOverride, session string) (bladeSeatReceipt, error) {
	if !validTrioSessionRe.MatchString(session) {
		return bladeSeatReceipt{}, errors.New("invalid blade session ID")
	}
	dir, err := bladeReceiptDir(stateDirOverride)
	if err != nil {
		return bladeSeatReceipt{}, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, session+".json"))
	if err != nil {
		return bladeSeatReceipt{}, err
	}
	return parseValidatedBladeReceipt(raw, session)
}

func bladeReceiptMatchesTask(rec bladeSeatReceipt, taskID string) bool {
	tid := strings.TrimSpace(taskID)
	if tid == "" {
		return true
	}
	return strings.TrimSpace(rec.TaskID) == tid || slices.Contains(rec.TaskIDs, tid)
}

type bladeTargetBinding struct {
	TargetSHA16     string
	VisibleSHA16    string
	SynthesisText   string
	EmbeddedBody    string
	Bound           bool
	RedactedAltered bool
}

// resolveBladeTargetBinding binds targetSHA16 strictly against the exact redacted target
// text that will actually be embedded into the final model prompt (single source of truth).
func sealedDigest(runID, text string) (string, error) {
	sha, _, err := sealCaliberASynthesis(runID, text)
	if err != nil || sha == "" {
		return "", evidenceGapErr("caliber seal failed")
	}
	full := wholeFileSHA16(text)
	if full == "" {
		return "", evidenceGapErr("caliber seal failed")
	}
	return full, nil
}

func resolveBladeTargetBinding(targetFilePath, targetSHA16, attachedFileRaw, attachedFileVisible, promptRaw, promptVisible string) (bladeTargetBinding, error) {
	if strings.TrimSpace(targetFilePath) != "" {
		raw, rerr := readPrompt(targetFilePath)
		if rerr != nil {
			return bladeTargetBinding{}, errors.New("ERR_TARGET_SYNTHESIS_INVALID: cannot read --target-file")
		}
		if strings.TrimSpace(raw) == "" {
			return bladeTargetBinding{}, errors.New("ERR_TARGET_SYNTHESIS_INVALID: --target-file is empty or whitespace-only")
		}
		rawSHA, visErr := sealedDigest("bus-verdict", raw)
		if visErr != nil {
			return bladeTargetBinding{}, visErr
		}
		if targetSHA16 != "" && rawSHA != targetSHA16 {
			return bladeTargetBinding{}, fmt.Errorf("ERR_TARGET_SHA16_MISMATCH: --target-file Caliber-A sha256_16=%s does not match --target-sha16=%s", rawSHA, targetSHA16)
		}
		visible := redact.RedactCrashText(raw)
		visSHA, visErr := sealedDigest("bus-verdict", visible)
		if visErr != nil {
			return bladeTargetBinding{}, visErr
		}
		altered := visSHA != rawSHA
		return bladeTargetBinding{
			TargetSHA16:     rawSHA,
			VisibleSHA16:    visSHA,
			SynthesisText:   visible,
			EmbeddedBody:    visible,
			Bound:           !altered,
			RedactedAltered: altered,
		}, nil
	}
	if targetSHA16 != "" {
		if attachedFileRaw != "" {
			rawSHA, rawErr := sealedDigest("bus-verdict", attachedFileRaw)
			visSHA, visErr := sealedDigest("bus-verdict", attachedFileVisible)
			if rawErr != nil || visErr != nil {
				return bladeTargetBinding{}, evidenceGapErr("caliber seal failed")
			}
			if rawSHA == targetSHA16 {
				altered := visSHA != targetSHA16
				return bladeTargetBinding{
					TargetSHA16:     targetSHA16,
					VisibleSHA16:    visSHA,
					EmbeddedBody:    attachedFileVisible,
					Bound:           !altered,
					RedactedAltered: altered,
				}, nil
			}
			if visSHA == targetSHA16 {
				return bladeTargetBinding{
					TargetSHA16:  targetSHA16,
					VisibleSHA16: visSHA,
					EmbeddedBody: attachedFileVisible,
					Bound:        true,
				}, nil
			}
		}
		if strings.TrimSpace(promptRaw) != "" {
			rawSHA, rawErr := sealedDigest("bus-verdict", promptRaw)
			visSHA, visErr := sealedDigest("bus-verdict", promptVisible)
			if rawErr != nil || visErr != nil {
				return bladeTargetBinding{}, evidenceGapErr("caliber seal failed")
			}
			if rawSHA == targetSHA16 {
				altered := visSHA != targetSHA16
				return bladeTargetBinding{
					TargetSHA16:     targetSHA16,
					VisibleSHA16:    visSHA,
					EmbeddedBody:    promptVisible,
					Bound:           !altered,
					RedactedAltered: altered,
				}, nil
			}
			if visSHA == targetSHA16 {
				return bladeTargetBinding{
					TargetSHA16:  targetSHA16,
					VisibleSHA16: visSHA,
					EmbeddedBody: promptVisible,
					Bound:        true,
				}, nil
			}
		}
		return bladeTargetBinding{}, fmt.Errorf("ERR_TARGET_SYNTHESIS_REQUIRED: --target-sha16=%s requires --target-file (or matching --file/--prompt-file) whose Caliber-A sha256_16 matches", targetSHA16)
	}
	return bladeTargetBinding{}, nil
}
