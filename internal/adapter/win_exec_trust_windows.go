package adapter

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/tongtou-matrix/tongtou-matrix/internal/brand"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func volumeIdentity(f *os.File) (string, error) {
	var i windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &i); err != nil {
		return "", err
	}
	if i.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || i.FileIndexHigh == 0 && i.FileIndexLow == 0 || i.NumberOfLinks != 1 {
		return "", ErrAdapterUnavailable
	}
	return fmt.Sprintf("%08x:%08x%08x", i.VolumeSerialNumber, i.FileIndexHigh, i.FileIndexLow), nil
}
func redirected(st os.FileInfo) bool {
	if st == nil {
		return true
	}
	data, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return !ok || data.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

func fixedVolumes() []string {
	mask, _ := windows.GetLogicalDrives()
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		vol := string(rune('A'+i)) + ":"
		ptr, _ := windows.UTF16PtrFromString(vol)
		var dst [512]uint16
		if _, e := windows.QueryDosDevice(ptr, &dst[0], 512); e != nil || !strings.HasPrefix(windows.UTF16ToString(dst[:]), `\Device\HarddiskVolume`) {
			continue
		}
		root, _ := windows.UTF16PtrFromString(vol + "\\")
		if windows.GetDriveType(root) == windows.DRIVE_FIXED {
			out = append(out, vol)
		}
	}
	return out
}
func registeredNode() string {
	key, e := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Node.js`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if e != nil {
		return ""
	}
	defer key.Close()
	s, t, e := key.GetStringValue("InstallPath")
	if e != nil || t != registry.SZ || !filepath.IsAbs(s) {
		return ""
	}
	return filepath.Clean(s)
}

// A machine record is a locator, never a grant to an ordinary writable root.
func systemOwned(path string) bool {
	sd, e := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if e != nil {
		return false
	}
	owner, _, e := sd.Owner()
	system := func(s *windows.SID) bool {
		return s.IsWellKnown(windows.WinLocalSystemSid) || s.IsWellKnown(windows.WinBuiltinAdministratorsSid) || s.String() == "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"
	}
	if e != nil || !system(owner) {
		return false
	}
	acl, _, e := sd.DACL()
	if e != nil || acl == nil {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var a *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &a) != nil {
			return false
		}
		if a.Header.AceType == windows.ACCESS_DENIED_ACE_TYPE || a.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			continue
		}
		if a.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			return false
		}
		const changes = windows.WRITE_DAC | windows.WRITE_OWNER | windows.DELETE | windows.GENERIC_ALL | windows.GENERIC_WRITE | windows.FILE_WRITE_DATA | windows.FILE_APPEND_DATA | windows.FILE_WRITE_ATTRIBUTES | windows.FILE_WRITE_EA | 0x40
		if a.Mask&changes != 0 && !system((*windows.SID)(unsafe.Pointer(&a.SidStart))) {
			return false
		}
	}
	return true
}

func (p *searchPolicy) local(path string) bool {
	if len(path) < 4 || !filepath.IsAbs(path) || len(filepath.VolumeName(path)) != 2 || filepath.Clean(path) != path || strings.ContainsAny(path[2:], ":~\x00\r\n") {
		return false
	}
	if !slices.Contains(p.fixed, strings.ToUpper(path[:2])) {
		return false
	}
	for _, part := range strings.Split(path[3:], "\\") {
		if strings.EqualFold(part, "Downloads") || strings.EqualFold(part, ".git") || strings.TrimRight(part, ". ") != part {
			return false
		}
	}
	for _, dir := range p.banned {
		if beneath(path, dir) {
			return false
		}
	}
	return true
}

// Check each component before following a redirect. Only a known version
// directory or controlled installation may be the destination of a link.
func (p *searchPolicy) walk(dir string, depth int) (string, error) {
	if depth > 4 || !p.local(dir) {
		return "", ErrAdapterUnavailable
	}
	cur := dir[:3]
	for _, part := range strings.Split(dir[3:], "\\") {
		if time.Now().After(p.deadline) {
			return "", os.ErrDeadlineExceeded
		}
		if _, e := os.Lstat(filepath.Join(cur, ".git")); !errors.Is(e, os.ErrNotExist) {
			return "", ErrAdapterUnavailable
		}
		cur = filepath.Join(cur, part)
		if !p.local(cur) {
			return "", os.ErrPermission
		}
		st, e := os.Lstat(cur)
		if e != nil {
			return "", e
		}
		if redirected(st) {
			target, e := os.Readlink(cur)
			if e != nil || !p.local(target) || !p.linkTarget(target) {
				return "", os.ErrPermission
			}
			cur, e = p.walk(target, depth+1)
			if e != nil {
				return "", e
			}
		} else if !st.IsDir() {
			return "", ErrAdapterUnavailable
		}
	}
	if _, e := os.Lstat(filepath.Join(cur, ".git")); !errors.Is(e, os.ErrNotExist) {
		return "", ErrAdapterUnavailable
	}
	real, e := filepath.EvalSymlinks(cur)
	if e != nil || !p.local(real) || !strings.EqualFold(real, cur) {
		return "", os.ErrPermission
	}
	return real, nil
}
func plainDirectory(dir string) bool {
	if len(dir) < 3 || len(filepath.VolumeName(dir)) != 2 {
		return false
	}
	return checkComponents(dir[:3], dir[3:]) == nil
}
func (p *searchPolicy) linkTarget(path string) bool {
	for _, d := range p.controlled {
		if strings.EqualFold(d, path) {
			return true
		}
	}
	for _, d := range p.versions {
		if strings.EqualFold(d, path) {
			return true
		}
	}
	return false
}
func (p *searchPolicy) addVersions(base, suffix string) {
	if !p.local(base) {
		return
	}
	root, e := p.candidate(base)
	if e != nil {
		return
	}
	f, e := os.Open(root)
	if e != nil {
		return
	}
	defer f.Close()
	names, _ := f.Readdirnames(25)
	if len(names) > 24 {
		p.truncated = true
		return
	}
	for _, n := range names {
		if !packageVersion.MatchString(strings.TrimPrefix(n, "v")) {
			continue
		}
		d := filepath.Join(root, n, suffix)
		p.versions = append(p.versions, d)
	}
}
func platformPolicy(workspace string, dirs []string, end time.Time) *searchPolicy {
	cwd, _ := os.Getwd()
	downloads, _ := windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DONT_VERIFY)
	home, _ := os.UserHomeDir()
	p := &searchPolicy{deadline: end, fixed: fixedVolumes(), registered: registeredNode(),
		banned: []string{cwd, workspace, os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP"), downloads, filepath.Join(home, "AppData", "Local", "Temp")}}
	p.allowed = p.local
	p.trusted = func(node string) bool {
		return systemOwned(node) && systemOwned(filepath.Dir(node)) && systemOwned(filepath.Dir(filepath.Dir(node)))
	}
	cache := map[string]struct {
		path string
		err  error
	}{}
	p.resolve = func(dir string) (string, error) {
		if r, ok := cache[dir]; ok {
			return r.path, r.err
		}
		real, e := p.walk(dir, 0)
		cache[dir] = struct {
			path string
			err  error
		}{real, e}
		return real, e
	}
	if dirs == nil {
		return p
	}
	if pf := machineProgramFiles(); pf != "" {
		p.controlled = append(p.controlled, filepath.Join(pf, "nodejs"))
	}
	for _, vol := range p.fixed {
		p.controlled = append(p.controlled, vol+`\Program Files\nodejs`)
		p.nodeDirs = append(p.nodeDirs, vol+`\nodejs`)
	}
	p.addVersions(os.Getenv("NVM_HOME"), "")
	p.addVersions(filepath.Join(os.Getenv("APPDATA"), "nvm"), "")
	p.addVersions(filepath.Join(os.Getenv("FNM_DIR"), "node-versions"), "installation")
	p.addVersions(filepath.Join(os.Getenv("APPDATA"), "fnm", "node-versions"), "installation")
	for _, root := range []string{os.Getenv("SCOOP"), filepath.Join(home, "scoop")} {
		for _, pkg := range []string{"nodejs", "nodejs-lts"} {
			p.addVersions(filepath.Join(root, "apps", pkg), "")
		}
	}
	p.nodeDirs = append(append(append(slices.Clone(p.controlled), p.nodeDirs...), dirs...), p.versions...)
	return p
}

func pinDir(create bool) (windows.Handle, error) {
	profile, e := windows.KnownFolderPath(windows.FOLDERID_Profile, windows.KF_FLAG_DONT_VERIFY)
	if e != nil {
		return 0, e
	}
	dir := filepath.Join(profile, ".tongtou-cli-bindings")
	if create {
		e = brand.EnsureProtectedLeaf(dir)
	} else {
		if _, e = os.Lstat(dir); e == nil {
			e = brand.VerifyProtectedLeafReadOnly(dir)
		}
	}
	if e != nil {
		return 0, e
	}
	return brand.OpenStateDir(dir, false)
}
func readPin(h windows.Handle, name string) (installationPin, error) {
	var pin installationPin
	b, e := brand.ReadStateFile(h, name+".json", 1024)
	if errors.Is(e, os.ErrNotExist) {
		return pin, nil
	}
	if e != nil || json.Unmarshal(b, &pin) != nil || pin.Revision == "" {
		return pin, ErrAdapterUnavailable
	}
	return pin, nil
}
func loadPin(name string) (installationPin, error) {
	h, e := pinDir(false)
	if errors.Is(e, os.ErrNotExist) {
		return installationPin{}, nil
	}
	if e != nil {
		return installationPin{}, e
	}
	defer windows.CloseHandle(h)
	return readPin(h, name)
}
func (d Discovery) UpdateBinding(workspace string) error {
	name := d.cli.Name
	if !knownCLI(name) || d.Fingerprint == "" {
		return ErrAdapterUnavailable
	}
	h, e := pinDir(true)
	if e != nil {
		return e
	}
	defer windows.CloseHandle(h)
	return d.commitPin(h, func() Discovery { return DiscoverCLI(name, workspace) })
}

func (d Discovery) commitPin(h windows.Handle, rediscover func() Discovery) error {
	name := d.cli.Name
	switch d.Reason {
	case "approval_required", "bound", "changed", "ambiguous":
	default:
		return ErrAdapterUnavailable
	}
	lock, e := brand.LockStateFile(h, "bindings.lock", true)
	if e != nil {
		return e
	}
	defer lock.Close()
	current, e := readPin(h, name)
	if e != nil || current.Revision != d.Revision {
		return ErrAdapterUnavailable
	}
	now := rediscover()
	if now.Revision != d.Revision || now.Fingerprint != d.Fingerprint || now.Reason != d.Reason {
		return ErrAdapterUnavailable
	}
	digest := now.Fingerprint
	if now.Reason == "bound" {
		digest = ""
	}
	b, e := json.Marshal(installationPin{digest, rand.Text()})
	if e != nil {
		return e
	}
	return brand.WriteStateFile(h, name+".json", b, false)
}

func localModelDirectory(path, workspace string) bool {
	p := platformPolicy(workspace, nil, time.Now().Add(100*time.Millisecond))
	_, e := p.candidate(path)
	return e == nil
}
