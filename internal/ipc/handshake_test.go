package ipc

import (
	"bufio"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestReadDesktopInitFrameStrictValidationAndBootstrapLockout(t *testing.T) {
	edPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubPEM := marshalPubPEM(t, edPub)
	tok := strings.Repeat("ab", 32) // 64 hex chars = 256-bit

	// Valid init frame passes when parent_pid == expectedParentPID.
	goodJSON, _ := json.Marshal(DesktopInitFrame{
		ProtoVer:        DesktopProtoV1,
		ClientPubKeyPEM: pubPEM,
		BootstrapToken:  tok,
		ParentPID:       4242,
	})
	f, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(goodJSON)+"\n")), 4242)
	if err != nil || f.ParentPID != 4242 || f.BootstrapToken != tok {
		t.Fatalf("valid init frame failed: %+v err=%v", f, err)
	}

	// Valid init frame with trailing whitespace passes.
	if fWS, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(goodJSON)+"   \t \n")), 4242); err != nil || fWS.ParentPID != 4242 {
		t.Fatalf("valid trailing whitespace must pass, got %+v err=%v", fWS, err)
	}
	// F6G-04: trailing closing delimiter or second JSON value MUST fail closed!
	if _, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(goodJSON)+"}\n")), 4242); !errors.Is(err, ErrInvalidInitFrame) {
		t.Fatalf("trailing } must fail closed, got %v", err)
	}
	if _, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(goodJSON)+` {"extra":1}`+"\n")), 4242); !errors.Is(err, ErrInvalidInitFrame) {
		t.Fatalf("second JSON object must fail closed, got %v", err)
	}

	// T-O1-05: Node MUST NOT supply process creation timestamp (unknown field rejected!).
	withTS := strings.TrimSuffix(string(goodJSON), "}") + `,"parent_start_time":123456}` + "\n"
	if _, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(withTS)), 4242); !errors.Is(err, ErrInvalidInitFrame) {
		t.Fatalf("unknown timestamp field must fail closed, got %v", err)
	}

	// T-O1-05: parent_pid != os.Getppid() rejected with ErrParentPIDMismatch!
	if _, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(goodJSON)+"\n")), 9999); !errors.Is(err, ErrParentPIDMismatch) {
		t.Fatalf("mismatched parent_pid must fail ErrParentPIDMismatch, got %v", err)
	}

	// Short token (<256-bit) rejected!
	shortJSON, _ := json.Marshal(DesktopInitFrame{
		ProtoVer: DesktopProtoV1, ClientPubKeyPEM: pubPEM, BootstrapToken: "deadbeef", ParentPID: 4242,
	})
	if _, err := ReadDesktopInitFrame(bufio.NewReader(strings.NewReader(string(shortJSON)+"\n")), 4242); !errors.Is(err, ErrInvalidInitFrame) {
		t.Fatalf("short bootstrap_token must be rejected, got %v", err)
	}

	// T-O1-06: One-time consume + 5 replay failures -> locked (6th returns ErrBootstrapLocked)!
	guard := NewBootstrapTokenGuard(tok, true) // already consumed at Contract L init
	for i := 1; i <= 5; i++ {
		if err := guard.VerifyAndConsume(tok); !errors.Is(err, ErrBootstrapReplay) {
			t.Fatalf("replay #%d expected ErrBootstrapReplay, got %v", i, err)
		}
	}
	if err := guard.VerifyAndConsume(tok); !errors.Is(err, ErrBootstrapLocked) {
		t.Fatalf("6th attempt must return ErrBootstrapLocked, got %v", err)
	}
}
