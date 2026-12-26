package main

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

const (
	maxProcessSteps = 64
	maxProcessRaw   = 2048
)

// Only host-generated IDs and titles cross the wire. Never serialize a
// provider frame, tool arguments, environment, session handle or raw tool ID.
type processStep struct {
	ID         string `json:"id"`
	Count      int    `json:"count"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	DurationMS int64  `json:"duration_ms"`
	ExitCode   *int   `json:"exit_code,omitempty"`
	Raw        string `json:"raw,omitempty"`
	Truncated  bool   `json:"truncated,omitempty"`
}

type processEvent struct {
	id, tool, command, output string
	status                    string
	exit                      *int
	duration                  int64
}

type processEntry struct {
	step                  processStep
	key                   string
	start                 time.Time
	toolHash, commandHash string
	restricted, conflict  bool
}

// One per execution, owned by the same serial reader as the text stream.
// Independent limits on records, updates and bytes also bound the browser.
type processSummary struct {
	scrubAuth          func(string) string
	emit               func(processStep)
	studio             *studioState
	entries            []*processEntry
	peer, full, closed bool
}

func newProcessSummary(emit func(processStep)) *processSummary {
	return &processSummary{emit: emit}
}

// Provider IDs can restart on a new invocation within the same seat.
func (p *processSummary) begin(s seatExecSpec) {
	if p == nil {
		return
	}
	p.closeOpen()
	for _, e := range p.entries {
		e.key = ""
	}
	p.peer = s.peer != nil || s.peerRound != nil || s.rootBridge != nil ||
		s.PeerChild || s.writeLease != nil || s.PeerTool != nil || hasPeerBridgeEnv(s.ExtraEnv)
}

func (p *processSummary) finish() {
	if p != nil && !p.closed {
		p.closeOpen()
		p.closed = true
	}
}

func (p *processSummary) closeOpen() {
	for _, e := range p.entries {
		if e.step.Status == "running" {
			e.step.Status = "unknown"
			e.step.DurationMS = time.Since(e.start).Milliseconds()
			p.publish(e)
		}
	}
}

func (p *processSummary) publish(e *processEntry) {
	e.step.Count = len(p.entries)
	e.step.Truncated = p.full
	p.emit(e.step)
}

func (p *processSummary) find(ev processEvent) *processEntry {
	var candidate *processEntry
	for _, e := range p.entries {
		if ev.id != "" && e.key == ev.id {
			return e
		}
		if ev.id == "" && ev.status != "running" && e.key == "" && e.step.Status == "running" {
			// Never assign an anonymous result to an arbitrary concurrent step.
			if candidate != nil {
				return nil
			}
			candidate = e
		}
	}
	return candidate
}

func newProcessEntry(ev processEvent, number int) *processEntry {
	title, shell := processTitle(ev.tool, ev.command)
	step := processStep{ID: strconv.Itoa(number), Title: title, Kind: "tool"}
	e := &processEntry{key: strings.Clone(ev.id), start: time.Now(), step: step, restricted: true}
	if shell {
		e.step.Kind = "command"
		e.toolHash = digestHex([]byte(ev.tool))
		if ev.command != "" {
			e.bindCommand(ev.command)
		}
	}
	return e
}

func (e *processEntry) bindCommand(command string) {
	e.commandHash = digestHex([]byte(command))
	e.restricted = !processPreviewCommand(command)
}

// An ID links events but never authorizes output from a different command.
// Claude may fill an initially empty Bash input in a second tool_use frame.
func (e *processEntry) match(ev processEvent) {
	if e.step.Kind != "command" || e.conflict {
		return
	}
	if ev.tool != "" && digestHex([]byte(ev.tool)) != e.toolHash {
		e.conflict = true
		return
	}
	if ev.command == "" {
		return
	}
	if e.commandHash == "" && ev.tool == "Bash" && ev.status == "running" && ev.id != "" {
		e.bindCommand(ev.command)
		e.step.Title = processExecutable(ev.command)
		return
	}
	e.conflict = digestHex([]byte(ev.command)) != e.commandHash
}

func (p *processSummary) record(ev processEvent) {
	if p.closed || p.emit == nil || len(ev.id) > 256 || ev.status == "" {
		return
	}
	e := p.find(ev)
	if e == nil {
		if ev.tool == "" {
			return
		}
		if len(p.entries) == maxProcessSteps {
			if !p.full {
				p.full = true
				p.publish(p.entries[maxProcessSteps-1])
			}
			return
		}
		e = newProcessEntry(ev, len(p.entries)+1)
		p.entries = append(p.entries, e)
	} else {
		if e.step.Status != "running" {
			return
		}
		e.match(ev)
		if ev.status == "running" {
			return
		}
	}
	e.step.Status = ev.status
	e.step.DurationMS = time.Since(e.start).Milliseconds()
	if ev.duration > 0 {
		e.step.DurationMS = ev.duration
	}
	if ev.status != "running" {
		e.step.ExitCode = ev.exit
		if ev.exit != nil && *ev.exit != 0 {
			e.step.Status = "error"
		}
		if e.step.Kind == "command" && ev.output != "" {
			e.step.Raw = "[REDACTED]"
			if !e.conflict && (!e.restricted || processStatusRE.MatchString(ev.output)) {
				e.step.Raw = p.cleanOutput(ev.output)
			}
		}
	}
	p.publish(e)
}

func processTitle(tool, cmd string) (string, bool) {
	switch tool {
	case "Bash", "command_execution", "commandExecution", "run_command", "run_terminal_command":
		return processExecutable(cmd), true
	case "Read", "read_file", "view_file", "read_resource":
		return "Read", false
	case "LS", "list_dir":
		return "List", false
	case "Grep", "Glob", "grep", "grep_search", "find_by_name":
		return "Search", false
	case "web_search", "webSearch", "WebSearch", "WebFetch", "search_web", "web_fetch":
		return "Web search", false
	case "file_change", "fileChange", "write_file", "write_to_file", "edit_file", "Edit", "Write", "MultiEdit", "search_replace":
		return "Edit", false
	case "mcp_tool_call", "mcpToolCall":
		return "MCP", false
	}
	return "Tool", false
}

var processExecutableRE = regexp.MustCompile(`^(?:/usr)?(?:/bin/)?(go (?:test|build|vet|list|fmt)|git (?:status|diff|log|show|branch|rev-parse)|npm (?:test|run)|go|git|npm|node|python3?|pytest|make|cargo|rg|grep|ls|cat|pwd|echo|printf|head|tail|wc|find|sed|awk|curl|gofmt)(?:\s|$)`)

func processInnerCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if m := shellWrapRe.FindStringSubmatch(cmd); len(m) == 2 {
		cmd = strings.Trim(m[1], "'\" ")
	}
	return cmd
}

func processExecutable(cmd string) string {
	if m := processExecutableRE.FindStringSubmatch(processInnerCommand(cmd)); len(m) == 2 {
		return strings.Clone(m[1])
	}
	return "Command"
}

// File dumps, environment queries, shell pipelines and unknown programs may
// return unlabeled secrets. Limit those commands to fixed status lines.
var processPreviewRE = regexp.MustCompile(`^(?:go (?:test|build|vet)|git status|npm test|cargo (?:build|test|check)|pytest)(?: [a-zA-Z0-9_./=-]+)*$`)

func processPreviewCommand(cmd string) bool {
	return len(cmd) <= 4096 && processPreviewRE.MatchString(processInnerCommand(cmd)) && !processPrivateRE.MatchString(cmd)
}

// Treat output as untrusted. Never show tool inputs, read-file contents,
// peer traffic, incremental fragments, incomplete PEM, or credential markers.
// Redact and check the complete result BEFORE truncating the preview.
var processPrivateRE = regexp.MustCompile(`(?i)authorization|cookie|bearer|private.key|secret|token|password|passwd|credential|api.?key|access.?key|tongtou.peer|peer[_-](?:cap|read|send)|[a-z0-9_+-]{32,}|://|\\u[0-9a-f]{4}|\b(?:sk-|ghp_|xai-|AIza)|\.env\b|\.ssh\b`)

// When a peer capability is in scope even a prefix of it must stay local.
// Accept only complete, fixed status lines, not arbitrary terminal text.
var processStatusRE = regexp.MustCompile(`^(?:PASS|FAIL|OK|ok|nothing to commit, working tree clean|(?:ok|FAIL)\tcommand-line-arguments\t[0-9]{1,5}\.[0-9]{3}s)(?:\r?\n)?$`)

func (p *processSummary) cleanOutput(raw string) string {
	const withheld = "[REDACTED]"
	if len(raw) > 64<<10 || !utf8.ValidString(raw) || p.peer && !processStatusRE.MatchString(raw) {
		return withheld
	}
	raw = stripANSI(raw)
	for _, r := range raw {
		if unicode.Is(unicode.Cf, r) || (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') {
			return withheld
		}
	}
	if webAuthFields.MatchString(raw) || (p.scrubAuth != nil && p.scrubAuth(raw) != raw) {
		return withheld
	}
	if processPrivateRE.MatchString(raw) || containsProcessSecret(raw) {
		return withheld
	}
	clean, err := cleanWebLog(p.studio.scrubLocalText(raw))
	if err != nil || redact.VerifyCleanMixedText([]byte(clean)) != nil {
		return withheld
	}
	if len(clean) > maxProcessRaw {
		n := maxProcessRaw - len("…")
		for !utf8.RuneStart(clean[n]) {
			n--
		}
		clean = clean[:n] + "…"
	}
	wire, err := json.Marshal(clean)
	if err != nil || verifyBytesWithRedactFinal(wire) != nil {
		return withheld
	}
	return strings.Clone(clean)
}

var processKeyRE = regexp.MustCompile(`(?i)(?:^|_)(?:KEY|TOKEN|PASSWORD|PASSWD|SECRET|COOKIE|CREDENTIALS?|AUTH|PEER_CAP|APIKEY)$`)

// Native CLI credentials can be inherited without being registered under
// Studio's TONGTOU_* API presets. Do not keep a copy on a warm seat.
func containsProcessSecret(raw string) bool {
	for _, pair := range os.Environ() {
		key, value, _ := strings.Cut(pair, "=")
		if value == "" || !processKeyRE.MatchString(key) {
			continue
		}
		if strings.Contains(raw, value) || strings.Contains(raw, url.QueryEscape(value)) {
			return true
		}
	}
	return false
}
