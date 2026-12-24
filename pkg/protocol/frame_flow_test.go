package protocol

import (
	"bytes"
	"errors"
	"testing"
)

func TestControlFrameRoundTripAnd64KiBCeiling(t *testing.T) {
	var buf bytes.Buffer
	in := ControlFrame{
		Version: FrameVersionV1,
		Type:    FrameTypeControl,
		Flags:   0x0003,
		Payload: []byte(`{"op":"ping"}`),
	}
	if err := WriteControlFrame(&buf, in, DesktopMaxFrameBytes); err != nil {
		t.Fatal(err)
	}
	got, err := ReadControlFrame(&buf, DesktopMaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != in.Version || got.Type != in.Type || got.Flags != in.Flags || !bytes.Equal(got.Payload, in.Payload) {
		t.Fatalf("frame roundtrip mismatch: got=%+v want=%+v", got, in)
	}

	// Exact 64 KiB boundary succeeds; 64 KiB + 1 byte fails closed with ErrFrameTooLarge!
	buf.Reset()
	maxFrame := ControlFrame{Version: FrameVersionV1, Type: FrameTypeEvent, Payload: make([]byte, DesktopMaxFrameBytes)}
	if err := WriteControlFrame(&buf, maxFrame, DesktopMaxFrameBytes); err != nil {
		t.Fatalf("64 KiB boundary must succeed, got %v", err)
	}
	if _, err := ReadControlFrame(&buf, DesktopMaxFrameBytes); err != nil {
		t.Fatalf("reading 64 KiB boundary failed: %v", err)
	}

	over := ControlFrame{Version: FrameVersionV1, Type: FrameTypeEvent, Payload: make([]byte, DesktopMaxFrameBytes+1)}
	if err := WriteControlFrame(&buf, over, DesktopMaxFrameBytes); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on write, got %v", err)
	}

	// Wire-level oversized header must fail closed BEFORE allocating payload!
	badHdr := []byte{FrameVersionV1, byte(FrameTypeEvent), 0, 0, 0x00, 0x01, 0x00, 0x01} // 65537
	if _, err := ReadControlFrame(bytes.NewReader(badHdr), DesktopMaxFrameBytes); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on read, got %v", err)
	}
	badVer := []byte{99, byte(FrameTypeEvent), 0, 0, 0, 0, 0, 0}
	if _, err := ReadControlFrame(bytes.NewReader(badVer), DesktopMaxFrameBytes); !errors.Is(err, ErrFrameVersionUnsupported) {
		t.Fatalf("expected ErrFrameVersionUnsupported, got %v", err)
	}
}

func TestDesktopFlowWindowHysteresisAndAckGuard(t *testing.T) {
	if _, err := NewFlowWindow(100, 100); !errors.Is(err, ErrFlowInvalidWatermarks) {
		t.Fatalf("equal watermarks must fail, got %v", err)
	}
	fw := NewDesktopFlowWindow()
	if fw.RecordSent(DesktopFlowHighWaterBytes - 1) {
		t.Fatal("below high-water must not pause")
	}
	if !fw.RecordSent(1) {
		t.Fatal("reaching 1 MiB high-water must pause")
	}
	// Acking down to lowWater+1 keeps paused (hysteresis!).
	paused, err := fw.RecordAck(DesktopFlowHighWaterBytes - DesktopFlowLowWaterBytes - 1)
	if err != nil || !paused {
		t.Fatalf("above low-water must remain paused, paused=%t err=%v", paused, err)
	}
	// Acking 1 more byte drops to 256 KiB low-water -> resumes!
	paused, err = fw.RecordAck(1)
	if err != nil || paused {
		t.Fatalf("at 256 KiB low-water must resume, paused=%t err=%v", paused, err)
	}
	// Over-acking fails closed with ErrFlowAckOverflow.
	if _, err := fw.RecordAck(DesktopFlowLowWaterBytes + 1); !errors.Is(err, ErrFlowAckOverflow) {
		t.Fatalf("expected ErrFlowAckOverflow, got %v", err)
	}
}
