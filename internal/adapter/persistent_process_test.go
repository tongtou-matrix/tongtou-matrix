package adapter

import (
	"strings"
	"testing"
)

func TestPersistentProcessObserverChecksIdentity(t *testing.T) {
	const start = `{"method":"item/started","params":{"threadId":"thread1","turnId":"turn1","item":{"type":"commandExecution","id":"cmd"}}}`
	const claude = `{"type":"stream_event","session_id":"session1","event":{"type":"content_block_start","content_block":{"type":"tool_use","id":"cmd","name":"Bash"}}}`
	for _, tc := range []struct {
		name, cli string
		frames    []string
		want      int
		fail      bool
	}{
		{"codex", "codex", []string{initOK, threadOK, turnOK, start, strings.Replace(start, "started", "completed", 1), turnItem, turnDone}, 2, false},
		{"stale", "codex", []string{initOK, threadOK, turnOK, strings.Replace(start, "turn1", "old", 1)}, 0, true},
		{"claude", "claude", []string{claude, claudeOK}, 1, false},
		{"wrong session", "claude", []string{`{"type":"system","session_id":"session2"}`, claude}, 0, true},
		{"nested", "claude", []string{strings.Replace(claude, "{", `{"parent_tool_use_id":"sub",`, 1), claudeOK}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := NewPersistentProtocol(tc.cli, "", "", "", false)
			w := persistentWire{frames: tc.frames}
			seen := 0
			p.SetProcessObserver(func(kind string, b []byte) {
				if !strings.Contains(string(b), `"cmd"`) {
					t.Fatal(kind, string(b))
				}
				seen++
			})
			err := w.run(p, "hello")
			p.SetProcessObserver(nil)
			if (err != nil) != tc.fail || seen != tc.want {
				t.Fatalf("result=%v events=%d", err, seen)
			}
		})
	}
}
