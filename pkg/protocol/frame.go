package protocol

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	// FrameVersionV1 is the frozen C2 control frame wire version (Plan V3.6 §3.2).
	FrameVersionV1 uint8 = 1
	// DesktopMaxFrameBytes is the C2 desktop control frame hard limit (64 KiB).
	DesktopMaxFrameBytes uint32 = 64 * 1024
	// frameHeaderBytes: 1B version + 1B type + 2B flags + 4B payload length.
	frameHeaderBytes = 8
)

// FrameType identifies the C2 control frame payload kind.
type FrameType uint8

const (
	FrameTypeControl FrameType = 1
	FrameTypeEvent   FrameType = 2
	FrameTypeFlowAck FrameType = 3
	FrameTypePing    FrameType = 4
	FrameTypeClose   FrameType = 5
)

var (
	// ErrFrameVersionUnsupported rejects unknown C2 frame versions fail-closed.
	ErrFrameVersionUnsupported = errors.New("protocol: unsupported frame version")
	// ErrFrameTypeInvalid rejects unknown C2 frame types fail-closed.
	ErrFrameTypeInvalid = errors.New("protocol: invalid frame type")
	// ErrFrameTooLarge rejects frames exceeding the configured maximum length (disconnect + audit).
	ErrFrameTooLarge = errors.New("protocol: frame payload exceeds hard limit")
)

// ControlFrame represents a length-prefixed versioned C2 frame (§3.2).
type ControlFrame struct {
	Version uint8
	Type    FrameType
	Flags   uint16
	Payload []byte
}

// Validate checks frame version, type, and hard byte ceiling.
func (f ControlFrame) Validate(maxBytes uint32) error {
	if maxBytes == 0 || maxBytes > DesktopMaxFrameBytes {
		maxBytes = DesktopMaxFrameBytes
	}
	if f.Version != FrameVersionV1 {
		return fmt.Errorf("%w: got %d", ErrFrameVersionUnsupported, f.Version)
	}
	switch f.Type {
	case FrameTypeControl, FrameTypeEvent, FrameTypeFlowAck, FrameTypePing, FrameTypeClose:
	default:
		return fmt.Errorf("%w: got %d", ErrFrameTypeInvalid, f.Type)
	}
	if uint64(len(f.Payload)) > uint64(maxBytes) {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(f.Payload), maxBytes)
	}
	return nil
}

// WriteControlFrame writes a validated length-prefixed C2 frame to w.
func WriteControlFrame(w io.Writer, f ControlFrame, maxBytes uint32) error {
	if f.Version == 0 {
		f.Version = FrameVersionV1
	}
	if err := f.Validate(maxBytes); err != nil {
		return err
	}
	var hdr [frameHeaderBytes]byte
	hdr[0] = f.Version
	hdr[1] = uint8(f.Type)
	binary.BigEndian.PutUint16(hdr[2:4], f.Flags)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(f.Payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(f.Payload) > 0 {
		if _, err := w.Write(f.Payload); err != nil {
			return err
		}
	}
	return nil
}

// ReadControlFrame reads a single C2 frame from r, failing closed on oversized or invalid headers.
func ReadControlFrame(r io.Reader, maxBytes uint32) (ControlFrame, error) {
	if maxBytes == 0 || maxBytes > DesktopMaxFrameBytes {
		maxBytes = DesktopMaxFrameBytes
	}
	var hdr [frameHeaderBytes]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return ControlFrame{}, err
	}
	f := ControlFrame{
		Version: hdr[0],
		Type:    FrameType(hdr[1]),
		Flags:   binary.BigEndian.Uint16(hdr[2:4]),
	}
	n := binary.BigEndian.Uint32(hdr[4:8])
	if f.Version != FrameVersionV1 {
		return ControlFrame{}, fmt.Errorf("%w: got %d", ErrFrameVersionUnsupported, f.Version)
	}
	switch f.Type {
	case FrameTypeControl, FrameTypeEvent, FrameTypeFlowAck, FrameTypePing, FrameTypeClose:
	default:
		return ControlFrame{}, fmt.Errorf("%w: got %d", ErrFrameTypeInvalid, f.Type)
	}
	if n > maxBytes {
		return ControlFrame{}, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, n, maxBytes)
	}
	if n > 0 {
		f.Payload = make([]byte, n)
		if _, err := io.ReadFull(r, f.Payload); err != nil {
			return ControlFrame{}, err
		}
	}
	return f, nil
}
