package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

var (
	errEvidenceInput = errors.New("invalid evidence input")
	errUploadSize    = errors.New("upload exceeds limit")
)

func (a *webApp) registerEvidence(mux *http.ServeMux) {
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
	if root == "" || !filepath.IsLocal(rel) || path.Clean(rel) != rel || rel == "." ||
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
			if err != nil || !hexDigest.Match(raw) {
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
		if errors.Is(err, errEvidenceInput) {
			evidenceInputError(w, err)
			return
		}
		http.Error(w, "local seal unavailable", 500)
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
	if len(data) > maxPackArtifact || evidence.ValidArtifactFilename(name) != nil || evidence.ValidArtifactFilename(strings.ToLower(name)) != nil ||
		strings.EqualFold(name, "trust-anchor.json") || strings.EqualFold(name, "transcript.key") ||
		strings.EqualFold(filepath.Ext(name), ".json") && redact.ValidateJSONStructure(data) != nil ||
		redact.VerifyCleanMixedText(data) != nil || redact.VerifyCleanMixedText([]byte(name)) != nil {
		return result, errEvidenceInput
	}
	if _, err := s.audit.VerifyAuditChain(); err != nil {
		return result, err
	}
	var rnd [16]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return result, err
	}
	id := "pack-" + hex.EncodeToString(rnd[:])
	stage, err := os.MkdirTemp(s.dir, ".seal-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(stage)
	demoPinMu.Lock()
	defer demoPinMu.Unlock()
	sealed, err := sealLocalPack(stage, id, name, data)
	if err != nil {
		return result, err
	}
	return publishEvidence(s, sealed, id)
}

// sealLocalPack reserves one anchor per output root. Keep each public anchor
// beside its corresponding pack so the signed directory remains immutable.
func publishEvidence(s *localState, sealed packResult, id string) (webPackResult, error) {
	var result webPackResult
	root := filepath.Join(s.dir, "evidence")
	parent, err := openEvidenceInput(root, "", true)
	if err != nil {
		return result, err
	}
	defer parent.Close()
	dir, anchor := filepath.Join(root, id), filepath.Join(root, id+".anchor.json")
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		return result, evidence.ErrPackExists
	}
	if err := os.Link(sealed.Anchor, anchor); err != nil {
		return result, err
	}
	if err := os.Remove(sealed.Anchor); err != nil {
		return result, errors.Join(err, os.Remove(anchor))
	}
	if err := os.Rename(sealed.Dir, dir); err != nil {
		return result, errors.Join(err, os.Remove(anchor))
	}
	payload, _ := json.Marshal(map[string]string{"anchor_sha256": sealed.AnchorSHA256})
	err = syncDir(parent)
	if err == nil {
		err = s.record(id, "pack", string(payload))
	}
	if err != nil {
		return result, errors.Join(err, os.Rename(dir, sealed.Dir), os.Remove(anchor))
	}
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'" }
	sealed.Dir, sealed.Anchor = dir, anchor
	sealed.VerifyCommand = fmt.Sprintf("tongtou verify --dir %s --anchor %s --anchor-sha256 %s", quote(dir), quote(anchor), sealed.AnchorSHA256)
	return webPackResult{packResult: sealed, PackID: id}, nil
}
