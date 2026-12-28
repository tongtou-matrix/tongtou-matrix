package adapter

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const scanOnly = "\x00discover"

// The private descriptor is only released for a resolved, eligible installation.
type Discovery struct {
	Reason, Fingerprint, Source, Location, Revision string
	cli                                             CLIExecutable
}

func (d Discovery) Executable() (CLIExecutable, error) {
	if d.Reason != "available" && d.Reason != "bound" {
		return CLIExecutable{}, ErrAdapterUnavailable
	}
	return d.cli, nil
}
func (d Discovery) Eligible() bool { _, e := d.Executable(); return e == nil }

func (c CLIExecutable) Current(dir string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	now, err := DiscoverCLI(c.lookup, dir).Executable()
	return err == nil && c.Identity != "" && c.Identity == now.Identity
}

var scans = make(chan struct{}, 8)

func DiscoverCLI(name, workspace string) Discovery {
	if runtime.GOOS != "windows" {
		c, e := ResolveCLI(name)
		if e != nil {
			return Discovery{Reason: "missing"}
		}
		st, e := os.Stat(c.Path)
		if e != nil || !st.Mode().IsRegular() {
			return Discovery{Reason: "incompatible"}
		}
		c.Identity = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s:%d:%d", c.Path, st.Size(), st.ModTime().UnixNano()))))
		return Discovery{Reason: "available", cli: c, Fingerprint: c.Identity}
	}
	incomplete := Discovery{Reason: "incomplete"}
	select {
	case scans <- struct{}{}:
	default:
		return incomplete
	}
	end := time.Now().Add(900 * time.Millisecond)
	result := make(chan Discovery, 1)
	go func() {
		defer func() { <-scans }()
		result <- discoverWindows(name, workspace, end)
	}()
	select {
	case d := <-result:
		return d
	case <-time.After(time.Until(end)):
		return incomplete
	}
}

func cleanDirectory(path string) (string, error) {
	if runtime.GOOS == "windows" && !plainDirectory(path) {
		return "", ErrAdapterUnavailable
	}
	return filepath.EvalSymlinks(path)
}
func checkComponents(root, rel string) error {
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if runtime.GOOS == "windows" && !strings.HasSuffix(root, "\\") {
			if _, err := os.Lstat(filepath.Join(root, ".git")); !errors.Is(err, os.ErrNotExist) {
				return ErrAdapterUnavailable
			}
		}
		root = filepath.Join(root, part)
		st, err := os.Lstat(root)
		if err != nil {
			return err
		}
		if redirected(st) {
			return ErrAdapterUnavailable
		}
	}
	return nil
}

type searchPolicy struct {
	deadline                                      time.Time
	truncated                                     bool
	versions, fixed, banned, nodeDirs, controlled []string
	registered                                    string
	allowed                                       func(string) bool
	resolve                                       func(string) (string, error)
	trusted                                       func(string) bool
}

func beneath(dir, root string) bool {
	if !filepath.IsAbs(root) {
		return false
	}
	rel, err := filepath.Rel(strings.ToLower(filepath.Clean(root)), strings.ToLower(dir))
	return err == nil && filepath.IsLocal(rel)
}

func (p *searchPolicy) candidate(dir string) (string, error) {
	if !p.allowed(dir) {
		return "", ErrAdapterUnavailable
	}
	real, e := p.resolve(dir)
	if e != nil {
		return "", e
	}
	if !p.allowed(real) {
		return "", ErrAdapterUnavailable
	}
	return real, nil
}

func knownCLI(name string) bool {
	switch name {
	case "agy", "claude", "codex", "grok", "gemini", "qwen", "kimi":
		return true
	}
	return false
}

func cliCandidates(name string, dirs []string) ([]string, bool) {
	base := filepath.Base(name)
	ext := filepath.Ext(base)
	stem := strings.ToLower(strings.TrimSuffix(base, ext))
	if !knownCLI(stem) || ext != "" && !validExt(ext) {
		return nil, false
	}
	if filepath.IsAbs(name) {
		if filepath.Clean(name) != name || ext == "" {
			return nil, false
		}
		return []string{name}, true
	}
	if name != base {
		return nil, false
	}
	var out []string
	if stem == "grok" && (ext == "" || strings.EqualFold(ext, ".exe")) {
		for _, dir := range []string{filepath.Join(os.Getenv("USERPROFILE"), ".grok", "bin"), os.Getenv("GROK_BIN_DIR")} {
			if filepath.IsAbs(dir) && filepath.Clean(dir) == dir {
				out = append(out, filepath.Join(dir, "grok.exe"))
			}
		}
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
			continue
		}
		if ext != "" {
			out = append(out, filepath.Join(dir, name))
			continue
		}
		for _, suffix := range []string{".exe", ".cmd", ".ps1"} {
			out = append(out, filepath.Join(dir, stem+suffix))
		}
	}
	return out, true
}
func validExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".exe", ".cmd", ".ps1":
		return true
	}
	return false
}

func discoverWindows(name, workspace string, end time.Time) Discovery {
	dirs := filepath.SplitList(os.Getenv("PATH"))
	if len(dirs) > 128 && !filepath.IsAbs(name) {
		return Discovery{Reason: "incomplete"}
	}
	paths, ok := cliCandidates(name, dirs)
	if !ok {
		return Discovery{Reason: "incompatible"}
	}
	p := platformPolicy(workspace, append([]string{}, dirs...), end)
	d := p.scan(paths)
	d.cli.lookup = name
	return d
}

func (p *searchPolicy) scan(paths []string) Discovery {
	seen := map[string]bool{}
	reason := "missing"
	var found []Discovery
	conflict := false
	for _, path := range paths {
		if time.Now().After(p.deadline) || len(found) > 8 {
			return Discovery{Reason: "incomplete"}
		}
		dir, e := p.candidate(filepath.Dir(path))
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			if e != ErrAdapterUnavailable {
				conflict = true
				reason = "inaccessible"
			}
			continue
		}
		file := filepath.Join(dir, filepath.Base(path))
		key := strings.ToLower(file)
		if seen[key] {
			continue
		}
		seen[key] = true
		st, err := os.Lstat(file)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || redirected(st) {
			conflict = true
			reason = "inaccessible"
			continue
		}
		c, err := resolveWindowsCLI(file, scanOnly)
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				conflict = true
				reason = "inaccessible"
			} else if strings.EqualFold(filepath.Base(file), "grok.cmd") {
				reason = grokWrapperIssue(file)
			} else if reason == "missing" {
				reason = "incompatible"
			}
			continue
		}
		hits, issue := p.interpreters(c)
		if issue == "incomplete" {
			return Discovery{Reason: issue}
		}
		if issue != "" {
			reason = issue
		}
		for _, hit := range hits {
			duplicate := false
			for _, prior := range found {
				if sameInvocation(prior.cli, hit.cli) {
					duplicate = true
					break
				}
			}
			if !duplicate {
				found = append(found, hit)
			}
		}
	}
	if len(found) == 0 {
		return Discovery{Reason: reason}
	}
	return selectInstallation(found, conflict)
}

func sameInvocation(a, b CLIExecutable) bool {
	if !strings.EqualFold(a.InstallRoot, b.InstallRoot) || !strings.EqualFold(a.binary, b.binary) || !slices.Equal(a.prefix, b.prefix) {
		return false
	}
	return strings.EqualFold(a.Path, b.Path) || len(a.files) > 0 && len(b.files) > 0 && slices.Equal(a.files, b.files)
}
func OllamaMetadata(workspace string) bool {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{os.Getenv("OLLAMA_MODELS"), filepath.Join(home, ".ollama", "models")} {
		if filepath.IsAbs(dir) && localModelDirectory(dir, workspace) {
			return true
		}
	}
	return false
}

func selectInstallation(found []Discovery, conflict bool) Discovery {
	d := found[0]
	for _, v := range found {
		if v.cli.Name == "grok" && v.Source == "native" {
			d = v
			break
		}
	}
	pin, err := loadPin(d.cli.Name)
	if err != nil {
		return Discovery{Reason: "state_error"}
	}
	for _, v := range found {
		if pin.Digest == v.Fingerprint && pin.Digest != "" {
			v.Reason = "bound"
			v.Revision = pin.Revision
			v.cli.Identity = v.Fingerprint + ":" + pin.Revision
			return v
		}
	}
	d.Revision = pin.Revision
	if pin.Digest != "" {
		d.Reason = "changed"
	} else if conflict || len(found) > 1 {
		d.Reason = "ambiguous"
	}
	return d
}

func (p *searchPolicy) interpreters(c CLIExecutable) ([]Discovery, string) {
	if c.binary != "" {
		d := p.describe(c, false)
		if d.Fingerprint == "" {
			return nil, "incomplete"
		}
		return []Discovery{d}, ""
	}
	dirs := p.nodeDirs
	if _, e := os.Lstat(filepath.Join(c.InstallRoot, "node.exe")); !errors.Is(e, os.ErrNotExist) {
		dirs = []string{c.InstallRoot}
	} else if p.truncated {
		return nil, "incomplete"
	}
	seen := map[string]bool{}
	var hits []Discovery
	issue := "node_missing"
	for _, dir := range dirs {
		if time.Now().After(p.deadline) || len(hits) > 8 {
			return nil, "incomplete"
		}
		real, e := p.candidate(dir)
		if e != nil || seen[strings.ToLower(real)] {
			continue
		}
		seen[strings.ToLower(real)] = true
		if proxyRoot(real) {
			issue = "node_proxy"
			continue
		}
		node, e := installedFile(real, "node.exe")
		if e != nil || !nativeImage(node) {
			continue
		}
		c.binary = node
		auto := p.autoNode(c.InstallRoot, real) && p.trusted(node)
		d := p.describe(c, auto)
		if d.Fingerprint == "" {
			return nil, "incomplete"
		}
		hits = append(hits, d)
	}
	if len(hits) == 0 {
		return nil, issue
	}
	return hits, ""
}

func proxyRoot(root string) bool {
	low := "/" + strings.ToLower(filepath.ToSlash(root)) + "/"
	for _, s := range []string{"/volta/", "/.volta/", "/shims/"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return beneath(root, os.Getenv("VOLTA_HOME"))
}
func (p *searchPolicy) autoNode(npm, dir string) bool {
	if !strings.EqualFold(dir, p.registered) || proxyRoot(dir) || slices.Contains(p.versions, dir) {
		return false
	}
	for _, root := range p.controlled {
		if strings.EqualFold(dir, root) {
			return true
		}
	}
	return strings.EqualFold(dir, npm) && strings.EqualFold(filepath.Base(dir), "npm") && !strings.Contains(strings.ToLower(dir), "scoop")
}

func (p *searchPolicy) describe(c CLIExecutable, auto bool) Discovery {
	sum := sha256.New()
	paths := append([]string{c.Path, c.binary}, c.files...)
	for _, path := range slices.Compact(paths) {
		if time.Now().After(p.deadline) || !p.allowed(filepath.Dir(path)) {
			return Discovery{}
		}
		id, e := fileDigest(path)
		if e != nil {
			return Discovery{}
		}
		fmt.Fprintf(sum, "%s\x00%s\x00", strings.ToLower(path), id)
	}
	c.Identity = fmt.Sprintf("%x", sum.Sum(nil))
	d := Discovery{Reason: "approval_required", Fingerprint: c.Identity, Source: "native", Location: filepath.VolumeName(c.Path) + "/…/" + filepath.Base(c.Path), cli: c}
	if len(c.files) > 0 {
		d.Source = "package"
		d.Location += " · " + filepath.VolumeName(c.binary) + "/…/" + filepath.Base(c.binary)
	}
	if auto {
		d.Reason = "available"
		d.Source = "registered_node"
	}
	return d
}

func fileDigest(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	st, e := f.Stat()
	const limit = 512 << 20
	if e != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return "", ErrAdapterUnavailable
	}
	id, e := volumeIdentity(f)
	if e != nil {
		return "", e
	}
	h := sha256.New()
	n, e := io.Copy(h, io.LimitReader(f, limit+1))
	if e != nil || n != st.Size() {
		return "", ErrAdapterUnavailable
	}
	after, e := os.Lstat(path)
	if e != nil || !os.SameFile(st, after) || !st.ModTime().Equal(after.ModTime()) {
		return "", ErrAdapterUnavailable
	}
	return fmt.Sprintf("%s:%x", id, h.Sum(nil)), nil
}

var grokEntry = regexp.MustCompile(`node_modules/((?:@[a-zA-Z0-9_-]+/)?[a-zA-Z0-9_-]+)/([a-zA-Z0-9_./-]+)"`)

func grokWrapperIssue(path string) string {
	const unknown = "source_unknown"
	raw, e := readCLIText(path)
	if e != nil {
		return unknown
	}
	m := grokEntry.FindStringSubmatch(strings.ReplaceAll(raw, "\\", "/"))
	if m == nil || m[1] == npmCLIs["grok"].pkg || !knownNodeShim(raw, ".cmd", strings.TrimSuffix(m[0], "\"")) {
		return unknown
	}
	manifest, e := installedFile(filepath.Dir(path), filepath.FromSlash("node_modules/"+m[1]+"/package.json"))
	if e != nil {
		return unknown
	}
	data, e := readCLIText(manifest)
	var meta struct {
		Name string
		Bin  map[string]string
	}
	if e == nil && redact.ValidateJSONStructure([]byte(data)) == nil && json.Unmarshal([]byte(data), &meta) == nil && meta.Name == m[1] && strings.TrimPrefix(meta.Bin["grok"], "./") == m[2] {
		return "other_grok_package"
	}
	return unknown
}

type installationPin struct{ Digest, Revision string }
