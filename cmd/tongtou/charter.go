package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	charterDirName  = ".tongtou"
	charterFileName = "charter.toml"
	charterMaxBytes = 16 << 10
)

type projectCharter struct {
	ProjectName string                  `json:"project_name"`
	Summary     string                  `json:"summary"`
	Tone        string                  `json:"tone"`
	Notes       []string                `json:"notes,omitempty"`
	Roles       map[string]*charterRole `json:"roles,omitempty"`
}

type charterRole struct {
	TitleEN *string `json:"title_en,omitempty"`
	TitleZH *string `json:"title_zh,omitempty"`
	DutyEN  *string `json:"duty_en,omitempty"`
	DutyZH  *string `json:"duty_zh,omitempty"`
}

type charterLoadResult struct {
	Source            string         `json:"source"`
	Disabled          bool           `json:"disabled"`
	Rejected          bool           `json:"rejected"`
	FallbackToBuiltin bool           `json:"fallback_to_builtin"`
	RejectReason      string         `json:"reject_reason,omitempty"`
	Charter           projectCharter `json:"charter"`
}

func loadCharter(workspace string) charterLoadResult {
	result := charterLoadResult{Source: "builtin", Disabled: os.Getenv("TONGTOU_DISABLE_CHARTER") == "1"}
	if result.Disabled || !filepath.IsAbs(workspace) {
		return result
	}
	data, err := readCharterFile(workspace)
	if err == nil && data == nil {
		return result
	}
	if err == nil {
		result.Charter, err = parseCharter(string(data))
	}
	if err != nil {
		return charterLoadResult{
			Source: "builtin", Rejected: true, FallbackToBuiltin: true, RejectReason: err.Error(),
		}
	}
	result.Source = "file"
	return result
}

func readCharterFile(workspace string) ([]byte, error) {
	dirPath := filepath.Join(workspace, charterDirName)
	dir, err := os.Lstat(dirPath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !dir.IsDir() {
		return nil, errors.New(".tongtou must be a readable directory and may not be a symlink")
	}

	path := filepath.Join(dirPath, charterFileName)
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !before.Mode().IsRegular() {
		return nil, errors.New("charter.toml must be a readable regular file and may not be a symlink")
	}
	if before.Size() > charterMaxBytes {
		return nil, errors.New("charter.toml exceeds 16 KiB")
	}

	file, err := openCharterFile(workspace)
	if err != nil {
		return nil, errors.New("could not safely open charter.toml")
	}
	defer file.Close()
	return readOpenedCharter(file, dirPath, path, dir, before)
}

func readOpenedCharter(file *os.File, dirPath, path string, dir, before os.FileInfo) ([]byte, error) {
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) {
		return nil, errors.New("charter.toml changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, charterMaxBytes+1))
	if err != nil {
		return nil, errors.New("could not read charter.toml")
	}
	if len(data) > charterMaxBytes {
		return nil, errors.New("charter.toml exceeds 16 KiB")
	}
	after, fileErr := os.Lstat(path)
	currentDir, dirErr := os.Lstat(dirPath)
	if fileErr != nil || dirErr != nil || !os.SameFile(dir, currentDir) ||
		!os.SameFile(opened, after) || after.Size() != int64(len(data)) || after.ModTime() != opened.ModTime() {
		return nil, errors.New("charter.toml or its directory changed while reading")
	}
	return data, nil
}

func invalidCharterText(data string) bool {
	if !utf8.ValidString(data) {
		return true
	}
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == 0x7f || (b < 0x20 && b != '\n' && b != '\r' && b != '\t') {
			return true
		}
	}
	return false
}

func parseCharter(data string) (projectCharter, error) {
	if invalidCharterText(data) {
		return projectCharter{}, errors.New("charter.toml contains invalid UTF-8 or control characters")
	}
	var charter projectCharter
	section := "charter"
	seenSections := map[string]bool{}
	seenKeys := map[[2]string]bool{}
	for i, raw := range strings.Split(data, "\n") {
		line := strings.Trim(raw, " \t\r")
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		case strings.HasPrefix(line, "["):
			next, err := parseCharterSection(line, seenSections)
			if err != nil {
				return projectCharter{}, fmt.Errorf("line %d: %w", i+1, err)
			}
			section = next
		default:
			if err := setCharterValue(&charter, section, line, seenKeys); err != nil {
				return projectCharter{}, fmt.Errorf("line %d: %w", i+1, err)
			}
		}
	}
	return charter, nil
}

func parseCharterSection(line string, seen map[string]bool) (string, error) {
	if !strings.HasSuffix(line, "]") {
		return "", errors.New("invalid section header")
	}
	name := strings.Trim(line[1:len(line)-1], " \t")
	switch name {
	case "charter", "roles.lead", "roles.deputy_a", "roles.deputy_b", "roles.blade":
	default:
		return "", errors.New("unknown charter section")
	}
	if seen[name] {
		return "", errors.New("duplicate charter section")
	}
	seen[name] = true
	return name, nil
}

func forbiddenCharterKey(key string) bool {
	switch strings.ToLower(key) {
	case "permission", "permissions", "provenance", "seal", "homepage", "homepages",
		"allowlist", "budget", "redact", "provider", "providers", "route", "routes",
		"default_route", "model", "models", "default_model", "default_effort", "effort",
		"command", "exec", "shell", "url", "endpoint", "token", "secret", "auto_approve",
		"autonomous", "bypass", "sandbox", "worktree":
		return true
	}
	return false
}

func setCharterValue(charter *projectCharter, section, line string, seen map[[2]string]bool) error {
	key, value, ok := strings.Cut(line, "=")
	if !ok {
		return errors.New("expected key = value")
	}
	key, value = strings.Trim(key, " \t"), strings.Trim(value, " \t")
	if forbiddenCharterKey(key) {
		return fmt.Errorf("forbidden charter key %q", strings.ToLower(key))
	}
	id := [2]string{section, key}
	if seen[id] {
		return errors.New("duplicate charter key")
	}
	seen[id] = true
	if section == "charter" {
		return charter.setProjectValue(key, value)
	}
	return charter.setRoleValue(strings.TrimPrefix(section, "roles."), key, value)
}

func (charter *projectCharter) setProjectValue(key, value string) error {
	var target *string
	limit := 80
	switch key {
	case "project_name":
		target = &charter.ProjectName
	case "tone":
		target = &charter.Tone
	case "summary":
		target, limit = &charter.Summary, 240
	case "notes":
		var err error
		charter.Notes, err = parseCharterNotes(value)
		return err
	default:
		return errors.New("unknown project charter key")
	}
	text, err := parseCharterString(value, limit)
	*target = text
	return err
}

func (charter *projectCharter) setRoleValue(role, key, value string) error {
	if charter.Roles == nil {
		charter.Roles = make(map[string]*charterRole)
	}
	display := charter.Roles[role]
	if display == nil {
		display = &charterRole{}
		charter.Roles[role] = display
	}
	var target **string
	limit := 80
	switch key {
	case "title_en":
		target = &display.TitleEN
	case "title_zh":
		target = &display.TitleZH
	case "duty_en":
		target, limit = &display.DutyEN, 240
	case "duty_zh":
		target, limit = &display.DutyZH, 240
	default:
		return errors.New("unknown role charter key")
	}
	text, err := parseCharterString(value, limit)
	*target = &text
	return err
}

func parseCharterString(value string, limit int) (string, error) {
	if !strings.HasPrefix(value, "\"") {
		return "", errors.New("expected double-quoted string")
	}
	text, err := strconv.Unquote(value)
	if err != nil || invalidCharterText(text) {
		return "", errors.New("invalid quoted string")
	}
	if utf8.RuneCountInString(text) > limit {
		return "", fmt.Errorf("string exceeds %d runes", limit)
	}
	return text, nil
}

func parseCharterNotes(value string) ([]string, error) {
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		return nil, errors.New("expected array of quoted notes")
	}
	rest := strings.Trim(value[1:len(value)-1], " \t")
	var notes []string
	for rest != "" {
		if len(notes) == 8 {
			return nil, errors.New("notes exceed 8 items")
		}
		literal, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return nil, errors.New("invalid quoted note")
		}
		note, err := parseCharterString(literal, 200)
		if err != nil {
			return nil, err
		}
		notes = append(notes, note)
		rest = strings.Trim(rest[len(literal):], " \t")
		if rest == "" {
			break
		}
		if rest[0] != ',' {
			return nil, errors.New("expected comma between notes")
		}
		rest = strings.Trim(rest[1:], " \t")
	}
	return notes, nil
}

func applyCharterToRoleCharters(base []seatRoleCharter, res charterLoadResult) []seatRoleCharter {
	if res.Source != "file" || res.Rejected || len(res.Charter.Roles) == 0 {
		return base
	}
	out := slices.Clone(base)
	for i := range out {
		seat := &out[i]
		if role := res.Charter.Roles[seat.Role]; role != nil {
			applyCharterCopy(&seat.TitleEN, role.TitleEN)
			applyCharterCopy(&seat.TitleZH, role.TitleZH)
			applyCharterCopy(&seat.DefaultDutyEN, role.DutyEN)
			applyCharterCopy(&seat.DefaultDutyZH, role.DutyZH)
		}
	}
	return out
}

func applyCharterCopy(target, value *string) {
	if value != nil {
		*target = *value
	}
}

func (s *studioState) workspaceCharter() charterLoadResult {
	if os.Getenv("TONGTOU_DISABLE_CHARTER") == "1" {
		return charterLoadResult{Source: "builtin", Disabled: true}
	}
	workspace, _ := s.validateWorkspacePath(s.getWorkspace())
	return loadCharter(workspace)
}

func (a *webApp) serveCharter(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	jsonReply(w, a.studio.workspaceCharter())
}
