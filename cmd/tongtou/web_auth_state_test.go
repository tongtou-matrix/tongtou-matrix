package main

import (
	"crypto/rand"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func waveApp(t *testing.T) (*webApp, *time.Time) {
	t.Helper()
	a := runApp(t, false)
	testWebOrigin(a)
	now := time.Now()
	a.auth.now = func() time.Time { return now }
	t.Cleanup(a.auth.shutdown)
	return a, &now
}

func issueCode(t *testing.T, g *webAuth) string {
	t.Helper()
	code, err := g.issuePair()
	if err != nil || len(code) != 22 {
		t.Fatal("code issuance failed")
	}
	return code
}

func TestWaveCPairLifetime(t *testing.T) {
	a, now := waveApp(t)
	g := a.auth
	check := func(code string, want int) {
		t.Helper()
		cookie, grant, status := g.exchange(code)
		if status != want || (status == 200) != (cookie != nil && grant.CSRFToken != "") {
			t.Fatalf("exchange status %d want %d", status, want)
		}
	}
	expired := issueCode(t, g)
	*now = now.Add(90 * time.Second)
	check(expired, 401)
	prior := issueCode(t, g)
	current := issueCode(t, g)
	check(prior, 401)
	for range 4 {
		check("wrong", 401)
	}
	check(current, 401)
	live := issueCode(t, g)
	check(live, 200)
	check(live, 401)
	check(live, 401)
	check(issueCode(t, g), 429)
	*now = now.Add(time.Minute)
	live = issueCode(t, g)
	*now = now.Add(90*time.Second - time.Nanosecond)
	check(live, 200)
}

func TestWaveCPairRace(t *testing.T) {
	a, _ := waveApp(t)
	code := issueCode(t, a.auth)
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 32 {
		wg.Go(func() {
			w := workbenchRequest(a, "POST", pairPath, `{"code":"`+code+`"}`, nil)
			switch w.Code {
			case 200:
				ok.Add(1)
			case 401, 429:
				if w.Header().Get("Set-Cookie") != "" || strings.Contains(w.Body.String(), "csrf_token") {
					t.Error("grant on rejection")
				}
			default:
				t.Errorf("pair status %d", w.Code)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 1 || len(a.auth.sessions) != 1 {
		t.Fatal("pair was not single use")
	}
}

func TestWaveCEntropyAndChannel(t *testing.T) {
	if _, err := newWebAuth(time.Now, strings.NewReader(""), false); err == nil {
		t.Fatal("failed open on entropy failure")
	}
	g, err := newWebAuth(time.Now, rand.Reader, false)
	if err != nil {
		t.Fatal(err)
	}
	code := issueCode(t, g)
	g.entropy = strings.NewReader("")
	if _, _, status := g.exchange(code); status != 503 {
		t.Fatal("session with failed entropy")
	}
	if _, _, status := g.exchange(code); status != 401 {
		t.Fatal("consumed code revived")
	}
	if _, err := g.issuePair(); err == nil {
		t.Fatal("issued without entropy")
	}
	file, err := os.CreateTemp(t.TempDir(), "output")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, fd := range []int{0, 1, 2, int(file.Fd())} {
		if privatePairPipe(fd) {
			t.Fatal("unsafe pairing fd")
		}
	}
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return
	}
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	if !privatePairPipe(int(write.Fd())) || privatePairPipe(int(read.Fd())) {
		t.Fatal("wrong pipe direction")
	}
}

func TestWaveCPageAndSessionBounds(t *testing.T) {
	a, now := waveApp(t)
	c := pairedFor(a)
	g := a.auth
	for i := 1; i < maxWebPages; i++ {
		child := tabClient(t, a, c, tabTicket(t, a, c), 200)
		if child.CSRFToken == c.CSRFToken {
			t.Fatal("reused page")
		}
	}
	briefStatus(t, workbenchRequest(a, "POST", ticketPath, "{}", c), 429)
	for i := 1; i < maxWebSessions; i++ {
		*now = now.Add(time.Minute)
		pairTestClient(a)
	}
	if _, _, status := g.exchange(issueCode(t, g)); status != 503 {
		t.Fatal("session bound")
	}
	*now = c.ExpiresAt
	if _, _, status := g.exchange(issueCode(t, g)); status != 200 {
		t.Fatal("expired sessions not reclaimed")
	}
}

func TestWaveCNonceRace(t *testing.T) {
	a, _ := waveApp(t)
	c := pairedFor(a)
	r := waveRequest(a, c, "GET", "/api/v1/snapshot")
	var wg sync.WaitGroup
	var count atomic.Int32
	for range 32 {
		wg.Go(func() {
			_, status := a.auth.authenticate(r.Clone(t.Context()))
			switch status {
			case http.StatusOK:
				count.Add(1)
			case http.StatusConflict:
			default:
				t.Errorf("nonce status %d", status)
			}
		})
	}
	wg.Wait()
	if count.Load() != 1 {
		t.Fatal("duplicate accepted")
	}
	for i := 1; i < maxWebNonces; i++ {
		if _, status := a.auth.authenticate(waveRequest(a, c, "GET", "/api/v1/snapshot")); status != 200 {
			t.Fatal(i)
		}
	}
	if _, status := a.auth.authenticate(waveRequest(a, c, "GET", "/api/v1/snapshot")); status != 401 {
		t.Fatal("page quota")
	}
	if _, status := a.auth.authenticate(r); status != 401 {
		t.Fatal("nonce history evicted")
	}
}
