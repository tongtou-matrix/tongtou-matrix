package main

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

type handoffRequest struct {
	ThreadID   string
	FromRole   string
	ToRole     string
	ToRoute    string
	Content    string
	Note       string
	Worktree   string
	Permission string
}

type deliveryRecord struct {
	ThreadID              string `json:"thread_id"`
	ToRole                string `json:"to_role"`
	OriginalBytes         int    `json:"original_bytes"`
	OriginalSHA256        string `json:"original_sha256"`
	DerivativeSHA256      string `json:"derivative_sha256,omitempty"`
	IsSanitizedDerivative bool   `json:"is_sanitized_derivative"`
	NoteSHA256            string `json:"note_sha256,omitempty"`
	SpillRel              string `json:"spill_rel,omitempty"`
	Staged                bool   `json:"staged"`
	Delivered             bool   `json:"delivered"`
}

type handoffAdmitted struct {
	Body     string
	Note     string
	WorkDir  string
	Label    string
	Provider string
	Delivery deliveryRecord
}

func admitHandoff(a *webApp, in handoffRequest) (handoffAdmitted, int, error) {
	if !utf8.ValidString(in.Content) || !utf8.ValidString(in.Note) {
		return handoffAdmitted{}, http.StatusBadRequest, evidenceGapErr("handoff payload contains invalid UTF-8")
	}
	var label, prov string
	known := false
	for _, m := range a.studio.models() {
		if m.Route == in.ToRoute {
			label, prov, known = m.Label, m.Provider, true
			break
		}
	}
	if !known {
		return handoffAdmitted{}, http.StatusBadRequest, evidenceGapErr("unknown target model route")
	}
	threadID := strings.TrimSpace(in.ThreadID)
	workDir, wCode, wErr := a.studio.resolveRequestWorktree(in.Worktree, threadID, in.Permission == "workspace")
	if wErr != nil {
		return handoffAdmitted{}, wCode, wErr
	}
	if redact.HasCrashForbiddenP3Marker([]string{in.Content, in.Note}) || redact.HasCoreP3Marker([]byte(in.Content)) || redact.HasCoreP3Marker([]byte(in.Note)) {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, evidenceGapErr("P3 secret material forbidden in cross-seat handoff")
	}
	if len(in.Content) > maxLosslessTransportBytes || len(in.Note) > maxLosslessTransportBytes {
		return handoffAdmitted{}, http.StatusRequestEntityTooLarge, evidenceGapErr("handoff field exceeds transport cap")
	}
	original := []byte(in.Content)
	rec := deliveryRecord{
		ThreadID: in.ThreadID, ToRole: in.ToRole,
		OriginalBytes: len(original), OriginalSHA256: digestHex(original),
	}
	body := in.Content
	if len(in.Content) > maxLosslessReviewItemBytes {
		spilled, err := spillLosslessBytes(a.studio.stateDir, original)
		if err != nil {
			return handoffAdmitted{}, http.StatusRequestEntityTooLarge, err
		}
		got, err := readSpilledBytes(a.studio.stateDir, spilled.RelPath, spilled.OriginalSHA256)
		if err != nil || len(got) != len(original) {
			return handoffAdmitted{}, http.StatusUnprocessableEntity, evidenceGapErr("lossless readback failed")
		}
		body = "[LOSSLESS rel=" + spilled.RelPath + " bytes=" + itoa(len(original)) + "]"
		rec.SpillRel = spilled.RelPath
		rec.Staged = true
	}
	note := in.Note
	if note != "" {
		rec.NoteSHA256 = digestHex([]byte(note))
		if len(note) > maxLosslessReviewItemBytes {
			spilled, err := spillLosslessBytes(a.studio.stateDir, []byte(note))
			if err != nil {
				return handoffAdmitted{}, http.StatusRequestEntityTooLarge, err
			}
			if _, err := readSpilledBytes(a.studio.stateDir, spilled.RelPath, spilled.OriginalSHA256); err != nil {
				return handoffAdmitted{}, http.StatusUnprocessableEntity, err
			}
			note = "[LOSSLESS rel=" + spilled.RelPath + "]"
		}
	}
	body = a.studio.scrubText(body)
	note = a.studio.scrubText(note)
	if !strings.HasPrefix(in.ToRoute, "cli:") {
		cleaned, cerr := cleanWebLog(body)
		if cerr != nil {
			return handoffAdmitted{}, http.StatusUnprocessableEntity, evidenceGapErr("redaction verification failed")
		}
		body = cleaned
	}
	classed, err := classifyDeliveryBytes(original, []byte(body))
	if err != nil || verifyBytesWithRedactFinal([]byte(body)) != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, evidenceGapErr("redaction verification failed")
	}
	rec.IsSanitizedDerivative = classed.IsSanitizedDerivative
	rec.DerivativeSHA256 = classed.DerivativeSHA256
	if err := saveDeliveryRecord(a.studio.stateDir, rec); err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	return handoffAdmitted{Body: body, Note: note, WorkDir: workDir, Label: label, Provider: prov, Delivery: rec}, 0, nil
}

func saveDeliveryRecord(stateDir string, rec deliveryRecord) error {
	if rec.OriginalSHA256 == "" {
		return evidenceGapErr("delivery record missing original digest")
	}
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return err
	}
	defer root.Close()
	name := "delivery-" + rec.OriginalSHA256 + ".json"
	raw, err := protocolJSON(rec)
	if err != nil {
		return err
	}
	f, err := root.OpenFile(name, osCreateFlags(), 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(raw)
	err = joinClose(werr, f)
	return err
}

func markDeliveryDelivered(stateDir, originalSHA string) {
	rec, err := loadDeliveryRecord(stateDir, originalSHA)
	if err != nil {
		return
	}
	rec.Delivered = true
	_ = saveDeliveryRecord(stateDir, rec)
}

func loadDeliveryRecord(stateDir, originalSHA string) (deliveryRecord, error) {
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return deliveryRecord{}, err
	}
	defer root.Close()
	raw, err := readSpillFile(root, "delivery-"+originalSHA+".json")
	if err != nil {
		return deliveryRecord{}, err
	}
	return decodeDeliveryRecord(raw)
}
