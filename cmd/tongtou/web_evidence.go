package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	errEvidenceInput = errors.New("invalid evidence input")
	errUploadSize    = errors.New("upload exceeds limit")
)

func (a *webApp) registerEvidence(mux webRoutes) {
	mux.HandleFunc("POST /api/v1/pack", a.servePack)
	mux.HandleFunc("POST /api/v1/verify", a.serveVerify)
	mux.HandleFunc("POST /api/v1/mcp/selfcheck", a.serveMCPSelfcheck)
}

func cleanWorktree(dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	path, err := packAbsolute(dir)
	if err != nil || path == filepath.Dir(path) {
		return "", errEvidenceInput
	}
	fd, err := openEvidenceInput(path, "", true)
	if err != nil {
		return "", errEvidenceInput
	}
	return path, fd.Close()
}

func worktreeInput(root, rel string) (string, error) {
	if root == "" || !filepath.IsLocal(rel) || filepath.ToSlash(filepath.Clean(rel)) != rel || rel == "." ||
		strings.ContainsAny(rel, "\\:") {
		return "", errEvidenceInput
	}
	return packAbsolute(filepath.Join(root, rel))
}

func evidenceInputError(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	if errors.Is(err, errUploadSize) || errors.As(err, &limit) {
		http.Error(w, "upload exceeds limit", http.StatusRequestEntityTooLarge)
		return
	}
	http.Error(w, "invalid evidence input", http.StatusBadRequest)
}

// Stream bounded MIME parts instead of ParseMultipartForm's disk spill.
// Parse raw filenames before basename stripping, rejecting directory tricks.
func evidenceUpload(r *http.Request, single bool) (map[string][]byte, string, error) {
	reader, err := r.MultipartReader()
	if err != nil {
		return nil, "", err
	}
	limit, remaining := 32, 2*maxPackArtifact
	if single {
		limit, remaining = 1, maxPackArtifact
	}
	files := make(map[string][]byte)
	pin := ""
	for {
		part, err := reader.NextRawPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, "", err
		}
		_, params, err := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
		if err != nil || part.Header.Get("Content-Transfer-Encoding") != "" {
			return nil, "", errEvidenceInput
		}
		name := params["filename"]
		if name == "" && !single && part.FormName() == "anchor_sha256" && pin == "" {
			raw, err := io.ReadAll(io.LimitReader(part, 65))
			if err != nil {
				return nil, "", err
			}
			if !hexDigest.Match(raw) {
				return nil, "", errEvidenceInput
			}
			pin = string(raw)
			continue
		}
		if len(files) >= limit || evidence.ValidPackID(name) != nil {
			return nil, "", errEvidenceInput
		}
		if !single && part.FormName() == "anchor" {
			name = "trust-anchor.json"
		}
		if _, ok := files[name]; ok {
			return nil, "", errEvidenceInput
		}
		data, err := readUpload(part, min(remaining, maxPackArtifact))
		if err != nil {
			return nil, "", err
		}
		remaining -= len(data)
		files[name] = data
	}
	if len(files) == 0 {
		return nil, "", errEvidenceInput
	}
	return files, pin, nil
}

func readUpload(reader io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if len(data) > limit {
		return nil, errUploadSize
	}
	return data, err
}

func (a *webApp) servePack(w http.ResponseWriter, r *http.Request) {
	var name string
	var data []byte
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	switch typ {
	case "multipart/form-data":
		files, _, err := evidenceUpload(r, true)
		if err != nil {
			evidenceInputError(w, err)
			return
		}
		for name, data = range files {
			break
		}
	case "application/octet-stream":
		name = r.Header.Get("X-Filename")
		if name == "" {
			name = "artifact.bin"
		}
		raw, err := readUpload(r.Body, maxPackArtifact)
		if err != nil {
			evidenceInputError(w, err)
			return
		}
		data = raw
	default:
		var input struct {
			Path string `json:"path"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		path, err := worktreeInput(a.worktree, input.Path)
		if err != nil {
			evidenceInputError(w, err)
			return
		}
		data, err = readEvidenceInput(path, a.state.dir, maxPackArtifact)
		if err != nil {
			evidenceInputError(w, err)
			return
		}
		name = filepath.Base(path)
	}
	result, err := sealArtifact(a.state, name, data)
	if err != nil {
		sealError(w, err)
		return
	}
	jsonReply(w, result)
}

type webPackResult struct {
	packResult
	PackID string `json:"pack_id"`
}

func sealEvidence(s *localState, data []byte) (any, error) {
	return sealArtifact(s, "run.json", data)
}

func sealArtifact(s *localState, name string, data []byte) (webPackResult, error) {
	var result webPackResult
	if len(data) > maxPackArtifact {
		return result, errUploadSize
	}
	if !filepath.IsLocal(name) || evidence.ValidArtifactFilename(name) != nil || evidence.ValidArtifactFilename(strings.ToLower(name)) != nil ||
		strings.EqualFold(name, "trust-anchor.json") || strings.EqualFold(name, "transcript.key") ||
		strings.EqualFold(filepath.Ext(name), ".json") && redact.ValidateJSONStructure(data) != nil ||
		redact.VerifyCleanMixedText(data) != nil || redact.VerifyCleanMixedText([]byte(name)) != nil {
		return result, errEvidenceInput
	}
	if _, err := s.audit.VerifyAuditChain(); err != nil {
		return result, evidenceStep("verify_audit", err)
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return result, evidenceStep("pack_id", err)
	}
	id := "pack-" + hex.EncodeToString(rnd[:])
	return stageAndPublishEvidence(s, id, name, data)
}

func stageAndPublishEvidence(s *localState, id, name string, data []byte) (result webPackResult, err error) {
	stage, err := os.MkdirTemp(s.dir, ".seal-")
	if err != nil {
		return result, evidenceStep("mk_stage", err)
	}
	defer func() {
		// Recovery still needs the original stage if a reverse move failed.
		if !errors.Is(err, errSealPending) {
			if cleanupErr := os.RemoveAll(stage); cleanupErr != nil {
				logEvidenceFailure(evidenceStep("clean_stage", cleanupErr))
			}
		}
	}()
	demoPinMu.Lock()
	defer demoPinMu.Unlock()
	sealed, err := sealLocalPack(stage, id, name, data)
	if err != nil {
		return result, evidenceStep("seal_local", err)
	}
	return publishEvidence(s, sealed, id)
}

// Each anchor lives beside the signed pack, outside its immutable contents.
func publishEvidence(s *localState, sealed packResult, id string) (webPackResult, error) {
	if evidence.ValidPackID(id) != nil {
		return webPackResult{}, evidenceStep("stat_target", errState)
	}
	dir := filepath.Join(s.dir, "evidence", id)
	if err := commitEvidence(s, sealed, id); err != nil {
		return webPackResult{}, err
	}
	sealed.Dir, sealed.Anchor = dir, dir+".anchor.json"
	sealed.VerifyCommand = localVerifyCommand(dir, sealed.Anchor, sealed.AnchorSHA256)
	return webPackResult{packResult: sealed, PackID: id}, nil
}

func checkEvidenceTarget(dir string) error {
	_, err := os.Lstat(dir)
	switch {
	case err == nil:
		return evidence.ErrPackExists
	case os.IsNotExist(err):
		return nil
	default:
		return err
	}
}

func recordEvidence(s *localState, id, pin string) error {
	payload, _ := json.Marshal(map[string]string{"anchor_sha256": pin})
	return evidenceStep("record_event", s.record(id, "pack", string(payload)))
}

var errSealPending = errors.New("evidence publication needs reconciliation")

type evidenceFailure struct {
	step  string
	cause error
}

func (e *evidenceFailure) Error() string { return e.step + ": " + e.cause.Error() }
func (e *evidenceFailure) Unwrap() error { return e.cause }

func evidenceStep(step string, err error) error {
	if err == nil {
		return nil
	}
	return &evidenceFailure{step, err}
}

// Only operation constants and numeric errno leave the error chain. Inspect
// the first failure separately so rollback cannot supply a misleading code.
func logEvidenceFailure(err error) {
	step := "unknown"
	var failure *evidenceFailure
	if errors.As(err, &failure) {
		step, err = failure.step, failure.cause
	}
	var errno syscall.Errno
	errors.As(err, &errno)
	slog.Error("evidence operation failed", "step", step, "errno", uint64(errno))
}

func sealError(w http.ResponseWriter, err error) {
	var limit *http.MaxBytesError
	switch {
	case errors.Is(err, errUploadSize), errors.As(err, &limit), errors.Is(err, errEvidenceInput):
		evidenceInputError(w, err)
	case errors.Is(err, evidence.ErrPackExists) && !errors.Is(err, errSealPending):
		http.Error(w, "evidence pack already exists", http.StatusConflict)
	default:
		logEvidenceFailure(err)
		http.Error(w, "local seal unavailable", http.StatusInternalServerError)
	}
}

func publishStep(step string, err error) error {
	if errors.Is(err, os.ErrExist) {
		err = fmt.Errorf("%w: %w", evidence.ErrPackExists, err)
	}
	return evidenceStep(step, err)
}
