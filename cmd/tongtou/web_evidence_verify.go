package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
)

type webVerifyInput struct {
	PackID     string                          `json:"pack_id"`
	Path       string                          `json:"path"`
	AnchorPath string                          `json:"anchor_path"`
	Pin        json.RawMessage                 `json:"anchor_sha256"`
	Current    *evidence.ProvenanceFingerprint `json:"current_fingerprint"`
}

type evidenceReport struct {
	Status       string `json:"status"`
	SchemaVer    string `json:"schema_ver,omitempty"`
	IntegrityOK  bool   `json:"integrity_ok"`
	SignatureOK  bool   `json:"signature_ok"`
	AnchorMatch  bool   `json:"anchor_match"`
	Freshness    string `json:"freshness"`
	OfficialPass bool   `json:"official_pass"`
}

func (a *webApp) serveVerify(w http.ResponseWriter, r *http.Request) {
	var in webVerifyInput
	var report evidenceReport
	var err error
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ == "multipart/form-data" {
		files, pin, readErr := evidenceUpload(r, false)
		if readErr != nil || pin == "" {
			evidenceInputError(w, readErr)
			return
		}
		anchor := files["trust-anchor.json"]
		delete(files, "trust-anchor.json")
		report, err = verifyCopies(a.state, files, anchor, pin, "", nil)
	} else {
		if !readJSON(w, r, &in) {
			return
		}
		var pin string
		if in.Pin != nil && (json.Unmarshal(in.Pin, &pin) != nil || !hexDigest.MatchString(pin)) {
			evidenceInputError(w, errEvidenceInput)
			return
		}
		switch {
		case in.PackID != "" && in.Path == "" && in.AnchorPath == "":
			report, err = verifyStoredEvidence(a.state, in.PackID, pin, in.Current)
		case in.Path != "" && in.PackID == "" && pin != "":
			report, err = a.verifyWorktree(in, pin)
		default:
			err = errEvidenceInput
		}
	}
	if err != nil {
		var failure *evidenceFailure
		if errors.As(err, &failure) {
			logEvidenceFailure(err)
			http.Error(w, "local verification unavailable", http.StatusInternalServerError)
		} else {
			evidenceInputError(w, err)
		}
		return
	}
	jsonReply(w, report)
}

// Look up the original digest from the verified journal. Never bootstrap
// trust by hashing today's anchor file or fallback from a user-supplied pin.
func verifiedPin(s *localState, id string) (string, error) {
	events, err := s.audit.ListEvents(id, 0)
	if err != nil {
		return "", evidenceStep("list_events", err)
	}
	for _, ev := range events {
		var summary struct {
			Pin string `json:"anchor_sha256"`
		}
		if ev.Kind == "pack" && json.Unmarshal([]byte(ev.PayloadSummaryJSON), &summary) == nil &&
			hexDigest.MatchString(summary.Pin) {
			return summary.Pin, nil
		}
	}
	return "", errEvidenceInput
}

func verifyStoredEvidence(s *localState, id, pin string, current *evidence.ProvenanceFingerprint) (evidenceReport, error) {
	if evidence.ValidPackID(id) != nil {
		return evidenceReport{}, errEvidenceInput
	}
	registered, err := verifiedPin(s, id)
	if err != nil {
		return evidenceReport{}, err
	}
	if pin == "" {
		pin = registered
	}
	if pin != registered {
		return rejectedEvidence(), nil
	}
	dir := filepath.Join(s.dir, "evidence", id)
	anchor := dir + ".anchor.json"
	data, err := readPrivateFile(filepath.Dir(anchor), filepath.Base(anchor), 64<<10)
	if err != nil && !errors.Is(err, errEvidenceInput) && !errors.Is(err, errUploadSize) {
		return evidenceReport{}, evidenceStep("read_stored_anchor", err)
	}
	if err != nil || digestHex(data) != pin {
		return rejectedEvidence(), nil
	}
	return pinnedReport(dir, anchor, pin, current), nil
}

// A CLI --out directory contains trust-anchor.json and evidence/<id>.
// anchor_path may instead specify a separate file under the same read root.
func (a *webApp) verifyWorktree(in webVerifyInput, pin string) (evidenceReport, error) {
	dir, err := worktreeInput(a.worktree, in.Path)
	if err != nil || evidence.ValidPackID(filepath.Base(dir)) != nil {
		return evidenceReport{}, errEvidenceInput
	}
	if in.AnchorPath == "" {
		parent := filepath.Dir(in.Path)
		if filepath.Base(parent) != "evidence" {
			return evidenceReport{}, errEvidenceInput
		}
		in.AnchorPath = filepath.ToSlash(filepath.Join(filepath.Dir(parent), "trust-anchor.json"))
	}
	path, err := worktreeInput(a.worktree, in.AnchorPath)
	if err != nil {
		return evidenceReport{}, err
	}
	anchor, err := readEvidenceInput(path, a.state.dir, 64<<10)
	if err != nil {
		return evidenceReport{}, err
	}
	files, err := copyWorktreePack(dir, a.state.dir)
	if err != nil {
		return evidenceReport{}, err
	}
	return verifyCopies(a.state, files, anchor, pin, filepath.Base(dir), in.Current)
}

func copyWorktreePack(dir, forbidden string) (map[string][]byte, error) {
	f, err := openEvidenceInput(dir, forbidden, true)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil {
		return nil, err
	}
	names, err := f.Readdirnames(33)
	if err != nil && !errors.Is(err, io.EOF) || len(names) > 32 {
		return nil, errEvidenceInput
	}
	files := map[string][]byte{}
	remaining := 2 * maxPackArtifact
	for _, name := range names {
		if evidence.ValidPackID(name) != nil {
			return nil, errEvidenceInput
		}
		b, err := readEvidenceInput(filepath.Join(dir, name), forbidden, min(remaining, maxPackArtifact))
		if err != nil {
			return nil, err
		}
		remaining -= len(b)
		files[name] = b
	}
	// Reject changed directory membership or replacement during selection.
	final, err := openEvidenceInput(dir, forbidden, true)
	if err != nil {
		return nil, err
	}
	defer final.Close()
	after, err := final.Stat()
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		return nil, errEvidenceInput
	}
	return files, nil
}

// External packs are verified on a private disposable copy. The verifier
// never follows a client-supplied path or writes back into the worktree.
func verifyCopies(s *localState, files map[string][]byte, anchor []byte, pin, id string, current *evidence.ProvenanceFingerprint) (evidenceReport, error) {
	reject := rejectedEvidence()
	if len(anchor) == 0 || len(anchor) > 64<<10 {
		return reject, errEvidenceInput
	}
	if digestHex(anchor) != pin {
		return reject, nil
	}
	if id == "" {
		var manifest struct {
			ID string `json:"pack_id"`
		}
		if json.Unmarshal(files["manifest.json"], &manifest) != nil || evidence.ValidPackID(manifest.ID) != nil {
			return reject, nil
		}
		id = manifest.ID
	}
	if !filepath.IsLocal(id) || evidence.ValidPackID(id) != nil {
		return reject, errEvidenceInput
	}
	stage, err := os.MkdirTemp(s.dir, ".verify-")
	if err != nil {
		return reject, evidenceStep("mk_verify_stage", err)
	}
	defer os.RemoveAll(stage)
	path := filepath.Join(stage, ".anchor")
	if err := os.WriteFile(path, anchor, 0600); err != nil {
		return reject, evidenceStep("write_verify_anchor", err)
	}
	dir := filepath.Join(stage, id)
	if err := os.Mkdir(dir, 0700); err != nil {
		return reject, evidenceStep("mk_verify_dir", err)
	}
	for name, data := range files {
		if evidence.ValidPackID(name) != nil || !filepath.IsLocal(name) {
			return reject, errEvidenceInput
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			return reject, errEvidenceInput
		}
		if err != nil {
			return reject, evidenceStep("open_verify_file", err)
		}
		_, err = f.Write(data)
		if err = errors.Join(err, f.Close()); err != nil {
			return reject, evidenceStep("write_verify_file", err)
		}
	}
	return pinnedReport(dir, path, pin, current), nil
}

func rejectedEvidence() evidenceReport {
	return evidenceReport{Status: "REJECT", Freshness: "UNKNOWN"}
}

// A user pin only establishes local trust. A known current fingerprint
// must be independently supplied to make a freshness comparison meaningful.
func pinnedReport(dir, path, pin string, current *evidence.ProvenanceFingerprint) evidenceReport {
	report := rejectedEvidence()
	demoPinMu.Lock()
	defer demoPinMu.Unlock()
	defer useEvidencePin(path, pin)()
	pub, err := evidence.TrustedOwnerKey(path)
	if err != nil {
		return report
	}
	report.AnchorMatch = true
	v, err := evidence.VerifyPackWithTrustAnchor(dir, pub)
	if err != nil {
		return report
	}
	report.SchemaVer = v.SchemaVer
	report.IntegrityOK = v.IntegrityOK
	if v.ManifestV2 == nil || !v.IntegrityOK {
		return report
	}
	report.SignatureOK = v.ManifestV2.Signature != ""
	if current != nil && !strings.EqualFold(v.ManifestV2.Fingerprint.SourceHeadSHA, "unobserved") {
		report.Freshness, _ = evidence.CheckFreshness(*v.ManifestV2, *current)
	}
	if isLocalPack(v, path, pin) {
		report.Status = "LOCAL_PASS"
	}
	return report
}
