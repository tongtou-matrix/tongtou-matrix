package main

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Counts refer to test and subtest events. Package summary events never
// inflate the case counts. Keep aggregate evidence, not unredacted names.
type goTestCounts struct {
	Run            int  `json:"run"`
	Pass           int  `json:"pass"`
	Fail           int  `json:"fail"`
	Skip           int  `json:"skip"`
	Cached         int  `json:"cached_packages"`
	Empty          int  `json:"empty_packages"`
	FailedPackages int  `json:"failed_packages"`
	Incomplete     bool `json:"incomplete"`
}

func (c *goTestCounts) gap() bool {
	return c != nil && (c.Skip > 0 || c.Empty > 0 || c.Cached > 0 || c.Incomplete)
}

func (c *goTestCounts) failed() bool {
	return c != nil && (c.Fail > 0 || c.FailedPackages > 0)
}

type goTestEvent struct {
	Action, Package, Test, Output string
	Cached                        bool
}

type goTestPackage struct {
	ran, cached, empty bool
	pending            int
}

type goTestStream struct {
	counts                      goTestCounts
	active                      map[string]*goTestPackage
	line                        []byte
	discard, structured, textOK bool
}

// Bound memory per record. An overlong event is a gap, never silently
// searched through a truncated prefix or suffix. Resume at the next LF.
func (s *goTestStream) write(data []byte) {
	for len(data) > 0 {
		part, rest, complete := bytes.Cut(data, []byte{'\n'})
		if len(s.line)+len(part) > 1<<20 {
			s.counts.Incomplete, s.discard = true, true
		}
		if !s.discard {
			s.line = append(s.line, part...)
		}
		if complete {
			s.flush()
		}
		data = rest
	}
}

func (s *goTestStream) flush() {
	line := bytes.TrimSpace(s.line)
	if !s.discard && len(line) > 0 {
		if line[0] == '{' {
			var ev goTestEvent
			if json.Unmarshal(line, &ev) != nil || ev.Action == "" {
				s.counts.Incomplete = true
			} else if ev.Package != "" || !strings.HasPrefix(ev.Action, "build-") {
				s.event(ev)
			}
		} else {
			s.text(string(line))
		}
	}
	s.line, s.discard = s.line[:0], false
}

func emptyGoOutput(line string) bool {
	return strings.Contains(line, "[no test files]") || strings.Contains(line, "[no tests to run]") ||
		strings.Contains(line, "testing: warning: no tests to run")
}

func (s *goTestStream) text(line string) {
	if strings.Contains(line, "--- SKIP:") {
		s.counts.Skip++
	}
	if strings.HasPrefix(line, "--- FAIL:") {
		s.counts.Fail++
	}
	if strings.HasPrefix(line, "FAIL\t") || line == "FAIL" {
		s.counts.FailedPackages++
	}
	if emptyGoOutput(line) {
		s.counts.Empty++
	}
	if strings.Contains(line, "(cached)") {
		s.counts.Cached++
	}
	if strings.HasPrefix(line, "ok ") || strings.HasPrefix(line, "ok\t") {
		s.textOK = true
	}
}

func (s *goTestStream) event(ev goTestEvent) {
	s.structured = true
	if s.active == nil {
		s.active = make(map[string]*goTestPackage)
	}
	p := s.active[ev.Package]
	if p == nil {
		if len(s.active) >= 16384 || len(ev.Package) > 4096 {
			s.counts.Incomplete = true
			return
		}
		p = &goTestPackage{}
		s.active[ev.Package] = p
	}
	if ev.Test != "" {
		s.testEvent(p, ev.Action)
		return
	}
	// A no-test package reports both an output line and a skip action.
	// Count each marker once, even when a terminal event is missing.
	if !p.empty && (ev.Action == "skip" || emptyGoOutput(ev.Output) || (ev.Action == "pass" && !p.ran)) {
		p.empty = true
		s.counts.Empty++
	}
	if !p.cached && (ev.Cached || strings.Contains(ev.Output, "(cached)")) {
		p.cached = true
		s.counts.Cached++
	}
	switch ev.Action {
	case "pass", "skip", "fail":
		if ev.Action == "fail" {
			s.counts.FailedPackages++
		}
		if p.pending != 0 {
			s.counts.Incomplete = true
		}
		delete(s.active, ev.Package)
	}
}

func (s *goTestStream) testEvent(p *goTestPackage, action string) {
	switch action {
	case "run":
		p.ran = true
		p.pending++
		s.counts.Run++
		return
	case "pass":
		s.counts.Pass++
	case "skip":
		s.counts.Skip++
	case "fail":
		s.counts.Fail++
	default:
		return
	}
	p.pending--
	if p.pending < 0 {
		s.counts.Incomplete = true
	}
}

func (s *goTestStream) finish(preset string) *goTestCounts {
	if preset != "go_test" && preset != "go_test_race" {
		return nil
	}
	s.flush()
	c := s.counts
	if s.structured {
		c.Incomplete = c.Incomplete || len(s.active) > 0 || c.Run == 0 || c.Run != c.Pass+c.Fail+c.Skip
	} else if !s.textOK {
		c.Incomplete = true
	}
	return &c
}

func detectGoTestGap(preset, text string) bool {
	var s goTestStream
	s.write([]byte(text))
	return s.finish(preset).gap()
}
