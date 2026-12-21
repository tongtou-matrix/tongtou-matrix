package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	progressActive     = "active_progress"
	progressHeartbeat  = "heartbeat_only"
	progressUnknown    = "stalled_unknown"
	progressCancelling = "cancelling"
	progressCancelled  = "cancelled"
)

// Display only. Neither the idle watchdog nor evidence processing reads this state.
type progressView struct {
	ProgressState  string     `json:"progress_state,omitempty"`
	Revision       uint64     `json:"revision"`
	LastIOAt       *time.Time `json:"last_io_at"`
	LastProgressAt *time.Time `json:"last_progress_at"`
	IOAgeMS        *int64     `json:"io_age_ms"`
	ProgressAgeMS  *int64     `json:"progress_age_ms"`
	CanCancel      bool       `json:"can_cancel"`
	ReapConfirmed  bool       `json:"reap_confirmed"`
	CleanupState   string     `json:"cleanup_state,omitempty"`
}

type progressTracker struct {
	mu             sync.Mutex
	ioAt, advanced time.Time
	revision       uint64
	state          string
	recent         [256][32]byte
	next           int
	phases         map[[32]byte]bool
}

var progressNoise = regexp.MustCompile(`(?i)^(?:\[?usage\b|(?:token[s]? )?usage[: =]|(?:heartbeat|ping|keep[- ]?alive)\b|(?:thought for |elapsed[: ]*)?[\d.: ]+(?:ms|s|m|sec)?$|\{ *"(?:usage|type" *: *"usage)")`)

func normalizedProgress(s string) string {
	s = strings.Join(strings.Fields(stripANSI(s)), " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Braille) || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
	s = strings.Trim(s, " \t|/-\\·●○◐◓◑◒⠋…")
	if progressNoise.MatchString(s) || strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) }) < 0 {
		return ""
	}
	return s
}

func (p *progressTracker) touch(now time.Time) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if now.After(p.ioAt) {
		p.ioAt = now
	}
}

func (p *progressTracker) text(now time.Time, value string) {
	if p == nil || value == "" {
		return
	}
	p.touch(now)
	for line := range strings.SplitSeq(value, "\n") {
		clean := normalizedProgress(line)
		if clean != "" {
			p.record(now, sha256.Sum256([]byte(clean)))
		}
	}
}

func (p *progressTracker) record(now time.Time, key [32]byte) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, seen := range p.recent {
		if key == seen {
			return
		}
	}
	p.recent[p.next] = key
	p.next = (p.next + 1) % len(p.recent)
	if now.After(p.advanced) {
		p.advanced = now
	}
}

// Only a first start followed by a matching terminal event is meaningful.
// Bound the set even if an upstream producer sends arbitrary identifiers.
func (p *progressTracker) phase(now time.Time, id string, start bool) {
	if p == nil || id == "" {
		return
	}
	p.touch(now)
	key := sha256.Sum256([]byte(id))
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.phases == nil {
		p.phases = make(map[[32]byte]bool)
	}
	running, seen := p.phases[key]
	if start && (seen || len(p.phases) >= 16384) || !start && !running {
		return
	}
	p.phases[key] = start
	if now.After(p.advanced) {
		p.advanced = now
	}
}

func displayAge(now, stamp time.Time) (*time.Time, *int64) {
	if stamp.IsZero() {
		return nil, nil
	}
	age := max(int64(0), now.Sub(stamp).Milliseconds())
	t := stamp.UTC()
	return &t, &age
}

func (p *progressTracker) view(now time.Time, stopping, done, failed bool) progressView {
	p.mu.Lock()
	defer p.mu.Unlock()
	v := progressView{ReapConfirmed: done && !failed, CanCancel: !done && !stopping}
	v.LastIOAt, v.IOAgeMS = displayAge(now, p.ioAt)
	v.LastProgressAt, v.ProgressAgeMS = displayAge(now, p.advanced)
	switch {
	case failed:
		v.ProgressState = progressCancelling
		v.CleanupState = "cleanup_unconfirmed"
	case stopping && done:
		v.ProgressState = progressCancelled
	case stopping:
		v.ProgressState = progressCancelling
	case done: // Natural completion has its own execution state.
	case !p.advanced.IsZero() && now.Sub(p.advanced) < 15*time.Second:
		v.ProgressState = progressActive
	case p.ioAt.After(p.advanced) && now.Sub(p.ioAt) < 30*time.Second:
		v.ProgressState = progressHeartbeat
	default:
		v.ProgressState = progressUnknown
	}
	if v.ProgressState != p.state {
		p.state = v.ProgressState
		p.revision++
	}
	v.Revision = p.revision
	return v
}

// Raw output is framed independently of pipe read sizes. Never publish it.
type progressLines struct {
	p       *progressTracker
	goTest  bool
	buf     []byte
	discard bool
}

func (l *progressLines) Write(b []byte) (int, error) {
	n := len(b)
	if n == 0 || l.p == nil {
		return n, nil
	}
	now := time.Now()
	l.p.touch(now)
	for len(b) > 0 {
		part, rest, lf := bytes.Cut(b, []byte{'\n'})
		if len(part)+len(l.buf) > 1<<20 {
			l.discard = true
		}
		if !l.discard {
			l.buf = append(l.buf, part...)
			if !l.goTest {
				for len(l.buf) >= 256 && utf8.RuneCount(l.buf) >= 256 {
					end := 0
					for range 256 {
						if !utf8.FullRune(l.buf[end:]) {
							break
						}
						_, size := utf8.DecodeRune(l.buf[end:])
						end += size
					}
					if utf8.RuneCount(l.buf[:end]) < 256 {
						break
					}
					l.p.text(now, string(l.buf[:end]))
					l.buf = l.buf[end:]
				}
			}
		}
		if lf {
			l.flush(now)
		}
		b = rest
	}
	return n, nil
}

func (l *progressLines) flush(now time.Time) {
	if !l.discard && !l.goTest {
		l.p.text(now, string(l.buf))
	}
	if !l.discard && l.goTest {
		var ev goTestEvent
		if json.Unmarshal(l.buf, &ev) == nil && ev.Package != "" && ev.Test != "" && !ev.Cached {
			switch ev.Action {
			case "run", "pass", "fail", "skip":
				l.p.phase(now, ev.Package+"\x00"+ev.Test, ev.Action == "run")
			}
		}
	}
	l.buf = nil
	l.discard = false
}
