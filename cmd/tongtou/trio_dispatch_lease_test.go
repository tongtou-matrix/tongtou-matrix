package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func meshCmd(bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// A real foreground TUI with bracketed paste, independent screen redraws,
// and a bus response emitted while the receiving turn is still BUSY.
func TestMeshPTYSeat(t *testing.T) {
	dir := os.Getenv("TT_SIM_DIR")
	if dir == "" {
		return
	}
	role := os.Getenv("TONGTOU_SEAT")
	write := func(file, text string) {
		if err := writeAtomicFile(filepath.Join(dir, file), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) string {
		text, err := meshCmd(filepath.Join(dir, "tongtou"), args...)
		return fmt.Sprint(err, " ", text)
	}
	tty := exec.Command("stty", "raw", "-echo")
	tty.Stdin = os.Stdin
	if err := tty.Run(); err != nil {
		t.Fatal(err)
	}
	ready := func(seq int) { fmt.Printf("\033[?2004h\033[2J\033[3J\033[HComplete %d\r\n› ", seq) }
	ready(0)
	in := bufio.NewReader(os.Stdin)
	seq, reads := 0, 0
	var draft string
	for {
		b, err := in.ReadByte()
		if err != nil {
			return
		}
		reads++
		write(role+".keys", fmt.Sprint(reads))
		switch b {
		case 27:
			tag := make([]byte, 5)
			if _, err := io.ReadFull(in, tag); err != nil || string(tag) != "[200~" {
				t.Fatal("paste start")
			}
			text, err := in.ReadString(27)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.ReadFull(in, tag); err != nil || string(tag) != "[201~" {
				t.Fatal("paste end")
			}
			draft = strings.ReplaceAll(strings.TrimSuffix(text, "\033"), "\r", "\n")
			if strings.Contains(draft, "dirty-check") {
				draft += " extraneous"
			}
			fmt.Print(strings.ReplaceAll(draft, "\n", "\r\n"))
		case '\r':
			seq++
			write(role+".entered", fmt.Sprint(seq))
			fmt.Print("\033[2J\033[3J\033[HThinking...\r\nEsc to interrupt")
			switch draft {
			case "forward", "reverse":
				target := "deputy_b"
				if draft == "reverse" {
					target = "lead"
				}
				write(draft+".reply", run("peer", "--state-dir", dir, "--to", target, "--wait-reply", "--timeout", "12s", draft+"-task"))
			case "/new", "/clear":
			default:
				write(role+".payload", draft)
				m := regexp.MustCompile(`^\[From (\w+) · to=(\w+) · dispatch=([\w-]+) · hop=1/1`).FindStringSubmatch(draft)
				if len(m) != 4 || m[2] != role || !strings.Contains(draft, "--reply-to "+m[3]) {
					t.Fatal(draft)
				}
				challenge := func() string {
					return strings.Join([]string{
						run("peer", "--state-dir", dir, "--to", "deputy_a", "nested"),
						run("trio", "--state-dir", dir, "--send", "--to", "lead", "--message", "nested"),
						run("trio", "--state-dir", dir, "--send", "--to", "deputy_a", "--reset-idle"),
					}, "\n")
				}
				forward := strings.HasSuffix(draft, "forward-task")
				if forward {
					write("before", challenge())
				}
				if strings.HasSuffix(draft, "no-reply") {
					for {
						if _, err := os.Stat(filepath.Join(dir, "release-timeout")); err == nil {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
				} else {
					write(role+".bus", run("bus", "send", "--state-dir", dir, "--to", m[1], "--reply-to", m[3], "--body", "received-by-"+role))
				}
				if forward {
					write("after", challenge())
					for {
						if _, err := os.Stat(filepath.Join(dir, "continue")); err == nil {
							break
						}
						time.Sleep(20 * time.Millisecond)
					}
				}
			}
			draft = ""
			ready(seq)
		default:
			draft += string(b)
			fmt.Printf("%c", b)
		}
	}
}

func TestLiveTmuxThreeSeatMeshSimulation(t *testing.T) {
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		t.Skip("tmux not installed")
	}
	t.Setenv("TMUX", "")
	t.Setenv("TONGTOU_PEER_CAP", "")
	t.Setenv("TONGTOU_PEER_URL", "")
	dir := testStateDir(t)
	sid := "tt-sim-" + strings.ToLower(rand.Text()[:10])
	bin := filepath.Join(dir, "tongtou")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	cmd := func(args ...string) string {
		t.Helper()
		out, err := meshCmd(tmux, append([]string{"-L", sid, "-f", "/dev/null"}, args...)...)
		if err != nil {
			t.Fatalf("%v: %s (%v)", args, out, err)
		}
		return out
	}
	defer exec.Command(tmux, "-L", sid, "kill-server").Run()
	roles := []string{"lead", "deputy_a", "deputy_b"}
	plan := trioPlan{Backend: "iterm2", Session: sid, Worktree: dir, TmuxPath: tmux}
	subs := map[string]string{}
	t.Setenv("TONGTOU_BUS_SESSION", sid)
	t.Setenv("TT_SIM_DIR", dir)
	for i, role := range roles {
		cli := []string{"agy", "gemini", "qwen"}[i]

		path := filepath.Join(dir, cli)
		if err := os.Symlink(os.Args[0], path); err != nil {
			t.Fatal(err)
		}
		sub := sid + "-" + strings.ReplaceAll(role, "_", "-")
		subs[role] = sub
		plan.Panes = append(plan.Panes, trioPanePlan{Role: role, CLI: cli})
		cmd("new-session", "-d", "-s", sub, "-c", dir, "-x", "240", "-y", "40", "exec env TONGTOU_SEAT="+role+" "+shellSingleQuote(path)+" -test.run '^TestMeshPTYSeat$'")
		for k, v := range map[string]string{"session": sid, "role": role, "worktree": dir} {
			cmd("set-option", "-p", "-t", "="+sub+":", "@tongtou_"+k, v)
		}
	}
	if err := saveTrioManifestWithState(dir, plan, subs); err != nil {
		t.Fatal(err)
	}
	socket := cmd("display-message", "-p", "-t", "="+subs["lead"]+":", "#{socket_path}")
	t.Setenv("TMUX", socket+",0,0")
	read := func(file string) string { raw, _ := os.ReadFile(filepath.Join(dir, file)); return string(raw) }
	state := func(role string) *trioSeatState {
		st, err := readTrioSeatState(dir, sid, role)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	until := func(name string, check func() bool) {
		t.Helper()
		for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
			if check() {
				return
			}
			time.Sleep(40 * time.Millisecond)
		}
		for _, r := range roles {
			t.Log("lease", state(r).InboundLease, cmd("capture-pane", "-p", "-J", "-S", "-40", "-t", "="+subs[r]+":"))
			t.Log(r, cmd("capture-pane", "-p", "-t", "="+subs[r]+":"), read(r+".bus"), state(r))
		}
		procs, _ := listSystemProcesses()
		for _, p := range procs {
			if strings.Contains(p.Args, sid) {
				t.Log(p)
			}
		}
		t.Fatal("timeout", name, read("forward.reply"), read("reverse.reply"), read("before"), read("after"))
	}
	for _, p := range plan.Panes {
		until("PTY readiness", func() bool {
			return probeTmuxSeat(tmux, subs[p.Role], sid, p.Role, p.CLI).Status == seatStatusReadyIdle
		})
	}
	idle := func() {
		until("lease cleanup", func() bool {
			for _, role := range roles {
				if state(role).InboundLease != nil {
					return false
				}
			}
			procs, err := listSystemProcesses()
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range procs {
				if strings.Contains(p.Args, sid) && strings.Contains(p.Args, "--watch-lease") {
					return false
				}
			}
			return true
		})
	}
	a, b := "deputy_a", "deputy_b"
	cmd("send-keys", "-t", "="+subs[a]+":", "forward", "Enter")
	until("submit forward", func() bool { return read(b+".payload") != "" })
	aKeys := read(a + ".keys")
	until("reply and nested", func() bool { return read("after") != "" && read("forward.reply") != "" })
	for _, phase := range []string{"before", "after"} {
		if strings.Count(read(phase), "ERR_NESTED_DISPATCH_FORBIDDEN") != 3 {
			t.Fatal(phase, read(phase))
		}
	}
	if read(a+".keys") != aKeys || read("lead.keys") != "" || state(b).InboundLease == nil || !strings.Contains(read("forward.reply"), "received-by-"+b) {
		t.Fatal(read("forward.reply"), state(b))
	}
	if err := writeAtomicFile(filepath.Join(dir, "continue"), nil); err != nil {
		t.Fatal(err)
	}
	idle()
	cmd("send-keys", "-t", "="+subs[b]+":", "reverse", "Enter")
	until("reverse", func() bool { return read("reverse.reply") != "" })
	if !strings.Contains(read("reverse.reply"), "received-by-lead") {
		t.Fatal(read("reverse.reply"))
	}
	idle()

	runAs := func(role string, args ...string) string {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, bin, args...)
		c.Env = append(os.Environ(), "TONGTOU_SEAT="+role)
		text, err := c.CombinedOutput()
		return fmt.Sprintf("%v %s", err, text)
	}
	reset := func(role, commandID string) {
		t.Helper()
		old := state(role).ResetEpoch
		out := runAs("lead", "trio", "--state-dir", dir, "--send", "--to", role, "--reset-idle", "--command-id", commandID)
		st := state(role)
		if !strings.Contains(out, "RESET_OK") || st.ResetEpoch != old+1 || st.RosterDelivered || st.InboundLease != nil {
			t.Fatal(out, st)
		}
	}
	reset(b, "before-parallel")
	for _, cross := range []bool{false, true} {
		ch := make(chan string, 2)
		for _, p := range [][2]string{{a, b}, {b, a}} {
			from, to := p[0], p[1]
			if !cross {
				from = "lead"
			}
			go func() { ch <- runAs(from, "peer", "--state-dir", dir, "--to", to, "parallel-task") }()
		}
		done := 0
		for range 2 {
			out := <-ch
			if strings.Contains(out, "DISPATCH_OK") {
				done++
			} else if !cross || !strings.Contains(out, "ERR_NESTED_DISPATCH_FORBIDDEN") {
				t.Fatal(out)
			}
		}
		idle()
		if done == 0 || !state(a).RosterDelivered || !state(b).RosterDelivered {
			t.Fatal("lost seat state")
		}
		for _, role := range []string{a, b} {
			payload := read(role + ".payload")
			if !cross && (!strings.Contains(payload, "[Peer Mesh]") || !strings.HasSuffix(payload, "parallel-task")) {
				t.Fatal(role, payload)
			}
		}
	}
	out := runAs(a, "peer", "--state-dir", dir, "--to", b, "--wait-reply", "--timeout", "100ms", "no-reply")
	active := state(b).InboundLease
	if active == nil || !strings.Contains(out, "ERR_PEER_REPLY_TIMEOUT submitted=true dispatch_id="+active.DispatchID) {
		t.Fatal(out, active)
	}
	if err := writeAtomicFile(filepath.Join(dir, "release-timeout"), nil); err != nil {
		t.Fatal(err)
	}
	idle()
	msg := strings.Repeat("x", 211) + "\nsecond line"
	out = runAs(a, "peer", "--state-dir", dir, "--to", b, "--wait-reply", msg)
	if !strings.Contains(out, "received-by-"+b) || !strings.HasSuffix(read(b+".payload"), msg) || strings.Contains(read(b+".payload"), "[Peer Mesh]") {
		t.Fatal(out, read(b+".payload"))
	}
	idle()
	reset(b, "before-draft")
	n := read(b + ".entered")
	out = runAs(a, "peer", "--state-dir", dir, "--to", b, msg+" dirty-check")
	if !strings.Contains(out, "ERR_DRAFT_OWNERSHIP_MISMATCH") || read(b+".entered") != n || state(b).InboundLease != nil || state(b).RosterDelivered {
		t.Fatal(out, state(b))
	}
}
