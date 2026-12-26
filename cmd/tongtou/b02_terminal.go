package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

type b02TrioPayload struct {
	From, Worktree, Pane string
	PID                  int
	To                   trioPaneManifest
	Reset                bool
	Message, Brief       string
}

func validB02TrioID(id string) bool {
	return id != "" && len(id) <= 128 && plainTrioArg.MatchString(id)
}

// The envelope includes its own reply ID. Derive the ID before constructing
// the envelope. Bind the full rendered envelope and exact brief in the WAL.
// A user intentionally repeating an identical request supplies a new round ID.
func b02TrioID(session, from, to, message string, reset bool, deps trioSendDeps) string {
	key := []string{"round", session, deps.commandID}
	if deps.commandID == "" {
		if deps.brief != "" {
			message = deps.brief
		}
		key = []string{"request", session, from, to, fmt.Sprint(reset), message}
	}
	raw, _ := json.Marshal(key)
	// The PTY echoes this identifier twice. Keep it compact so the full
	// envelope survives canonical line limits. WAL request hashes remain full.
	return "dsp-" + digestHex(raw)[:32]
}

// Terminal input never certifies that the requested action completed.
// The reply cursor appends evidence only for a correlated reply.
func b02TerminalDispatch(e b02Effect, send func() error) error {
	return b02Dispatch(e, func() (b02Result, error) { return b02Result{}, send() })
}

func b02PeerDispatch(client *http.Client, req *http.Request, to string, body []byte) ([]peerDispatchReply, error) {
	to = strings.ToLower(strings.TrimSpace(to))
	if to == "" {
		to = "all"
	}
	session := os.Getenv("TONGTOU_PEER_SESSION")
	if session == "" {
		session = "peer-bridge"
	}
	e := b02Effect{Dir: os.Getenv("TONGTOU_PEER_STATE_DIR"), Session: session, Entry: "peer-cli", Target: to, ID: os.Getenv("TONGTOU_PEER_TURN") + ":" + digestHex(body),
		Payload: struct {
			Endpoint string
			Body     []byte
		}{req.URL.String(), body}}
	var parsed struct {
		OK      bool                `json:"ok"`
		Replies []peerDispatchReply `json:"replies"`
	}
	err := b02Dispatch(e, func() (b02Result, error) {
		resp, err := client.Do(req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
				return b02Result{}, fmt.Errorf("peer dispatch timed out waiting for teammate reply: %w", err)
			}
			return b02Result{}, fmt.Errorf("peer dispatch failed: %w", err)
		}
		defer resp.Body.Close()
		const limit = 4 << 20
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil {
			return b02Result{}, err
		}
		if len(raw) > limit {
			return b02Result{}, errors.New("peer dispatch response too large")
		}
		if resp.StatusCode != http.StatusOK {
			return b02Result{}, fmt.Errorf("peer dispatch HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return b02Result{}, err
		}
		if !parsed.OK || len(parsed.Replies) == 0 {
			return b02Result{}, errors.New("missing peer results")
		}
		seen := make(map[string]bool)
		for _, r := range parsed.Replies {
			if !validSeatRoleSet[r.Role] || seen[r.Role] || (to != "all" && to != "*" && to != r.Role) {
				return b02Result{}, errors.New("unmatched peer result")
			}
			seen[r.Role] = true
			if r.Status != "done" || r.Error != "" || !b02Answer(r.Output) {
				return b02Result{}, nil
			}
		}
		return b02Result{Evidence: string(raw), Verified: true}, nil
	})
	return parsed.Replies, err
}

func (w *trioWatchdog) b02Restart(bin string, pane trioPaneManifest, probe seatLiveProbe, command string, incident int) error {
	dir, err := resolveStateDir(w.StateDir)
	if err != nil {
		return err
	}
	e := b02Effect{Dir: dir, Session: w.Session, Entry: "trio-restart", Target: pane.Role,
		ID: fmt.Sprintf("%s-%d", pane.Role, incident),
		Payload: struct {
			Command, Pane, Worktree string
			PID                     int
		}{command, probe.PaneID, probe.WatermarkWT, probe.PanePID}}
	return b02Infrastructure(e, func() (b02Result, error) {
		if err := saveWatchRestartCount(w.StateDir, w.Session, pane.Role, incident); err != nil {
			return b02Result{}, fmt.Errorf("restart count persist failed; 0 keys sent: %w", err)
		}
		execFn := w.Runner
		if execFn == nil {
			execFn = defaultTmuxRunner
		}
		if _, err := execFn(bin, "send-keys", "-l", "-t", probe.PaneID, "--", command); err != nil {
			return b02Result{}, fmt.Errorf("auto-restart literal send failed: %w", err)
		}
		if _, err := execFn(bin, "send-keys", "-t", probe.PaneID, "Enter"); err != nil {
			return b02Result{}, fmt.Errorf("auto-restart Enter failed: %w", err)
		}
		return b02Result{}, nil
	})
}
