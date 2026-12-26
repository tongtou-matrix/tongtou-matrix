package main

import (
	"crypto/rand"
	"net/http"
	"os"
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
	InstanceID            string `json:"instance_id"`
	OriginalBytes         int    `json:"original_bytes"`
	OriginalSHA256        string `json:"original_sha256"`
	DerivativeBytes       int    `json:"derivative_bytes,omitempty"`
	DerivativeSHA256      string `json:"derivative_sha256,omitempty"`
	IsSanitizedDerivative bool   `json:"is_sanitized_derivative"`
	NoteOriginalBytes     int    `json:"note_original_bytes,omitempty"`
	NoteDerivativeBytes   int    `json:"note_derivative_bytes,omitempty"`
	NoteSHA256            string `json:"note_sha256,omitempty"`
	NoteOriginalSHA256    string `json:"note_original_sha256,omitempty"`
	NoteDerivativeSHA256  string `json:"note_derivative_sha256,omitempty"`
	SpillRel              string `json:"spill_rel,omitempty"`
	NoteSpillRel          string `json:"note_spill_rel,omitempty"`
	Staged                bool   `json:"staged"`
	Delivered             bool   `json:"delivered"`
	Failed                bool   `json:"failed"`
}

type handoffAdmitted struct {
	root     *os.Root // owned by the handler until terminal settlement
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
	originalContent := []byte(in.Content)
	originalNote := []byte(in.Note)
	root, err := openLosslessRoot(a.studio.stateDir)
	if err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	defer func() {
		if root != nil {
			root.Close()
		}
	}()
	body, spillRel, err := deliverVerifiedField(root, in.Content)
	if err != nil {
		return handoffAdmitted{}, handoffIOStatus(err), err
	}
	note, noteRel, err := deliverVerifiedField(root, in.Note)
	if err != nil {
		return handoffAdmitted{}, handoffIOStatus(err), err
	}
	body, err = scrubHandoffField(a, in.ToRoute, body)
	if err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	note, err = scrubHandoffField(a, in.ToRoute, note)
	if err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	classed, err := classifyDeliveryBytes(originalContent, []byte(body))
	if err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	noteClassed, err := classifyDeliveryBytes(originalNote, []byte(note))
	if err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	rec := deliveryRecord{
		ThreadID: in.ThreadID, ToRole: in.ToRole, InstanceID: rand.Text(),
		OriginalBytes: len(originalContent), OriginalSHA256: classed.OriginalSHA256,
		IsSanitizedDerivative: classed.IsSanitizedDerivative, DerivativeSHA256: classed.DerivativeSHA256,
		SpillRel: spillRel, NoteSpillRel: noteRel, Staged: true,
	}
	if classed.IsSanitizedDerivative {
		rec.DerivativeBytes = len(body)
	}
	if len(originalNote) > 0 {
		rec.NoteOriginalBytes = len(originalNote)
		rec.NoteOriginalSHA256 = noteClassed.OriginalSHA256
		rec.NoteSHA256 = noteClassed.OriginalSHA256
		if noteClassed.IsSanitizedDerivative {
			rec.NoteDerivativeSHA256 = noteClassed.DerivativeSHA256
			rec.NoteDerivativeBytes = len(note)
		}
	}
	if err := writeDeliveryRecord(root, rec); err != nil {
		return handoffAdmitted{}, http.StatusUnprocessableEntity, err
	}
	admitted := handoffAdmitted{root: root, Body: body, Note: note, WorkDir: workDir, Label: label, Provider: prov, Delivery: rec}
	root = nil
	return admitted, 0, nil
}

func deliverVerifiedField(root *os.Root, raw string) (string, string, error) {
	if len(raw) <= maxLosslessReviewItemBytes {
		return raw, "", nil
	}
	spilled, err := spillIntoRoot(root, []byte(raw))
	if err != nil {
		return "", "", err
	}
	name, err := spillBaseName(spilled.RelPath)
	if err != nil {
		return "", "", err
	}
	got, err := readSpillFile(root, name)
	if err != nil || len(got) != len(raw) || digestHex(got) != spilled.OriginalSHA256 {
		return "", "", evidenceGapErr("lossless readback failed")
	}
	return string(got), spilled.RelPath, nil
}

func scrubHandoffField(a *webApp, route, text string) (string, error) {
	text = a.studio.scrubText(text)
	if !strings.HasPrefix(route, "cli:") {
		cleaned, err := cleanWebLog(text)
		if err != nil {
			return "", evidenceGapErr("redaction verification failed")
		}
		text = cleaned
	}
	if verifyBytesWithRedactFinal([]byte(text)) != nil {
		return "", evidenceGapErr("redaction verification failed")
	}
	return text, nil
}

func handoffIOStatus(err error) int {
	if err != nil && strings.Contains(err.Error(), "cap") {
		return http.StatusRequestEntityTooLarge
	}
	return http.StatusUnprocessableEntity
}

func saveDeliveryRecord(stateDir string, rec deliveryRecord) error {
	if rec.InstanceID == "" {
		return evidenceGapErr("delivery record missing instance id")
	}
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return writeDeliveryRecord(root, rec)
}

func writeDeliveryRecord(root *os.Root, rec deliveryRecord) error {
	if root == nil || rec.InstanceID == "" || strings.ContainsAny(rec.InstanceID, `/\.`) {
		return evidenceGapErr("delivery instance id rejected")
	}
	if err := verifyLosslessRoot(root); err != nil {
		return err
	}
	name := "delivery-" + rec.InstanceID + ".json"
	raw, err := protocolJSON(rec)
	if err != nil {
		return err
	}
	tmp := ".tmp-" + name + "-" + strings.ToLower(rand.Text())
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(raw)
	if err = joinClose(werr, f); err != nil {
		_ = root.Remove(tmp)
		return err
	}
	if err = verifyLosslessRoot(root); err == nil {
		err = root.Rename(tmp, name)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return err
	}
	return verifyLosslessRoot(root)
}

func loadDeliveryRecord(stateDir, instanceID string) (deliveryRecord, error) {
	if instanceID == "" || strings.ContainsAny(instanceID, `/\.`) {
		return deliveryRecord{}, evidenceGapErr("delivery instance id rejected")
	}
	root, err := openLosslessRoot(stateDir)
	if err != nil {
		return deliveryRecord{}, err
	}
	defer root.Close()
	raw, err := readSpillFile(root, "delivery-"+instanceID+".json")
	if err != nil {
		return deliveryRecord{}, err
	}
	return decodeDeliveryRecord(raw)
}
