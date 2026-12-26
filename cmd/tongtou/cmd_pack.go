package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/evidence"
	"github.com/tongtou-matrix/tongtou-matrix/internal/provenance"
	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	localPackTier   = "DEV_TEST_ONLY_NON_PRODUCTION"
	packUsage       = "usage: tongtou pack --artifact FILE --out DIR [--task ID] [--worktree DIR] [--json]"
	maxPackArtifact = 16 << 20 // evidence's per-file read limit
)

type packResult struct {
	Dir           string `json:"dir"`
	Anchor        string `json:"anchor"`
	AnchorSHA256  string `json:"anchor_sha256"`
	VerifyCommand string `json:"verify_command"`
	KeyTier       string `json:"key_tier"`
	OfficialPass  bool   `json:"official_pass"`
}

func runPack(args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(os.Stdout, packUsage)
		fmt.Fprintln(os.Stdout, "Use a regular file up to 16 MiB. --worktree roots and confines the input.")
		fmt.Fprintln(os.Stdout, "Use a new or empty --out outside Git with no group/world writable ancestors.")
		fmt.Fprintln(os.Stdout, localPackTier+" protects local integrity only. Save the original anchor SHA-256 separately.")
		return nil
	}
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	input := fs.String("artifact", "", "regular file")
	output := fs.String("out", "", "new or empty directory outside Git")
	task := fs.String("task", "local-pack", "pack ID")
	worktree := fs.String("worktree", "", "optional artifact root")
	asJSON := fs.Bool("json", false, "JSON output")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *input == "" || *output == "" {
		return errors.New(packUsage)
	}
	if evidence.ValidPackID(*task) != nil || redact.VerifyCleanMixedText([]byte(*task)) != nil {
		return errors.New("invalid --task ID")
	}
	path, err := packArtifactPath(*input, *worktree)
	if err != nil {
		return err
	}
	raw, err := readPackArtifact(path)
	if err != nil {
		return err
	}
	out, err := preparePackOutput(*output)
	if err != nil {
		return err
	}
	result, err := sealLocalPack(out, *task, filepath.Base(path), raw)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	_, err = fmt.Fprintf(os.Stdout, "%s (local signature only, no review approval)\n%s\n", result.KeyTier, result.VerifyCommand)
	return err
}

func packAbsolute(path string) (string, error) {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", errors.New("parent traversal and .git paths are forbidden")
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil || !utf8.ValidString(abs) || strings.IndexFunc(abs, unicode.IsControl) >= 0 {
		return "", errors.New("invalid pack path")
	}
	// macOS exposes its per-user temporary directory under the /var alias.
	if runtime.GOOS == "darwin" && strings.HasPrefix(abs, "/var/") {
		abs = "/private" + abs
	}
	return abs, nil
}

func packArtifactPath(input, worktree string) (string, error) {
	if worktree != "" && !filepath.IsAbs(input) {
		// Keep parent components visible to packAbsolute before cleaning.
		input = worktree + string(filepath.Separator) + input
	}
	path, err := packAbsolute(input)
	if err != nil {
		return "", err
	}
	if worktree != "" {
		root, err := packAbsolute(worktree)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil || !filepath.IsLocal(rel) || rel == "." {
			return "", errors.New("artifact must be under --worktree")
		}
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", errors.New("artifact unavailable or symlink in path")
	}
	name := filepath.Base(path)
	if evidence.ValidArtifactFilename(name) != nil || evidence.ValidArtifactFilename(strings.ToLower(name)) != nil {
		return "", errors.New("invalid or reserved artifact filename")
	}
	return path, nil
}

func readPackArtifact(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPackArtifact {
		return nil, errors.New("artifact must be a regular file up to 16 MiB")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errors.New("cannot open artifact")
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !os.SameFile(info, before) {
		return nil, errors.New("artifact changed during open")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxPackArtifact+1))
	if err != nil || len(raw) > maxPackArtifact {
		return nil, errors.New("cannot read artifact within 16 MiB")
	}
	after, err := f.Stat()
	if err != nil || int64(len(raw)) != before.Size() || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, errors.New("artifact changed during read")
	}
	if strings.EqualFold(filepath.Ext(path), ".json") && redact.ValidateJSONStructure(raw) != nil {
		return nil, errors.New("invalid JSON artifact")
	}
	if err := redact.VerifyCleanMixedText(raw); err != nil {
		return nil, errors.New("artifact failed content checks, redact before packing")
	}
	return raw, nil
}

// Check the same isolation constraints as evidence before writing even the anchor.
func preparePackOutput(output string) (string, error) {
	out, err := packAbsolute(output)
	if err != nil {
		return "", err
	}
	dir := filepath.VolumeName(out) + string(filepath.Separator)
	for _, part := range strings.Split(strings.TrimPrefix(out, dir), string(filepath.Separator)) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); !os.IsNotExist(err) || strings.EqualFold(part, ".git") {
			return "", evidence.ErrGitWorktreeForbidden
		}
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			if err := os.Mkdir(dir, 0700); err != nil {
				return "", errors.New("cannot create --out")
			}
			continue
		}
		if err != nil || !info.IsDir() || info.Mode().Perm()&0022 != 0 {
			return "", errors.New("--out requires real directories without group or world write access")
		}
	}
	f, err := os.Open(out)
	if err != nil {
		return "", errors.New("cannot open --out")
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != io.EOF {
		return "", errors.New("--out must be empty")
	}
	return out, nil
}

func sealLocalPack(out, task, name string, raw []byte) (packResult, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return packResult{}, err
	}
	defer clear(priv)
	key, sha := hex.EncodeToString(pub), digestHex(pub)
	anchor, err := json.Marshal(evidence.TrustAnchor{
		SchemaVer: "v1", TaskID: task, KeyTier: localPackTier,
		OwnerPubKeyHex: key, OwnerPubKeySHA256: sha,
		CapabilityPubKeyHex: key, CapabilityPubKeySHA256: sha,
		OSIsolationStatus: "ephemeral_test", IssuedAtUTC: time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		return packResult{}, err
	}
	path, pin := filepath.Join(out, "trust-anchor.json"), digestHex(anchor)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return packResult{}, fmt.Errorf("cannot create trust anchor: %w", err)
	}
	_, err = f.Write(anchor)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return packResult{}, errors.Join(err, os.Remove(path))
	}
	defer useEvidencePin(path, pin)()
	dir, err := buildLocalPack(out, task, name, raw, pub, priv, pin)
	if err != nil {
		return packResult{}, errors.Join(err, os.Remove(path))
	}
	verified, err := evidence.VerifyPack(dir)
	if err != nil {
		return packResult{}, fmt.Errorf("local seal failed verification: %w", err)
	}
	if !isLocalPack(verified, path, pin) {
		return packResult{}, errors.New("local seal failed verification")
	}
	command := localVerifyCommand(dir, path, pin)
	return packResult{Dir: dir, Anchor: path, AnchorSHA256: pin, VerifyCommand: command, KeyTier: localPackTier}, nil
}

func localVerifyCommand(dir, path, pin string) string {
	quote := func(s string) string {
		// PowerShell doubles embedded apostrophes in literal strings.
		if runtime.GOOS == "windows" {
			return "'" + strings.ReplaceAll(s, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	return fmt.Sprintf("tongtou verify --dir %s --anchor %s --anchor-sha256 %s", quote(dir), quote(path), pin)
}

// Use the signed V2 fast path. No author, votes, repository snapshot or audit
// chain is inferred from a file. The signature also binds the exact anchor bytes.
func buildLocalPack(out, task, name string, raw []byte, pub ed25519.PublicKey, priv ed25519.PrivateKey, pin string) (string, error) {
	roles, _ := provenance.G1Roles(provenance.DomainWorkspace)
	cfg := evidence.ConfigProjectionV1{
		ConfigProjectionVersion: evidence.ConfigProjectionVerV1,
		GovernanceDomain:        provenance.DomainWorkspace, PolicyMode: provenance.PolicyFast,
		RouteMode: "fast", CriteriaVersion: localPackTier, AuthorizedVoterRoles: roles,
	}
	policy := provenance.PolicySnapshotV2{GovernanceDomain: cfg.GovernanceDomain, PolicyMode: cfg.PolicyMode}
	if err := evidence.SignPolicyV2(&policy, priv); err != nil {
		return "", err
	}
	dir, _, err := evidence.BuildPackV2(evidence.PackInputV2{
		StateDir: out, PackID: task, ObjectID: "local-pack-" + pin,
		WorkflowContext: provenance.WorkflowQAConsultation,
		RouteMode:       cfg.RouteMode, PolicyMode: cfg.PolicyMode, BillingMode: evidence.BillingZeroLocal,
		ConfigProjection: &cfg, PolicySnapshot: policy,
		Fingerprint: evidence.ProvenanceFingerprint{
			SourceHeadSHA: "unobserved", SourceTreeSHA: "unobserved",
			CriteriaVersion: cfg.CriteriaVersion, InputAndDependencyDigest: digestHex(raw),
		},
		Rollback: map[string][]evidence.RollbackEntry{"entries": {}}, Summary: "objective: local signature only, no review approval\n",
		Attachments: map[string][]byte{name: raw}, PinnedOfficialPubKey: pub, ManifestSigningKey: priv,
	})
	return dir, err
}
