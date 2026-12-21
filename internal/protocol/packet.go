// Package protocol defines the on-wire framing used between ncCmdExe peers.
//
// Frame layout (binary, big-endian):
//
//	┌──────────┬────────────────┬──────────────────┐
//	│ type (1) │ length (4)     │ payload (N)      │
//	└──────────┴────────────────┴──────────────────┘
package protocol

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
)

// ── Message types ─────────────────────────────────────────────────────────────

const (
	// Data / relay
	MsgText uint8 = 0x00 // raw relay bytes

	// Screen streaming
	MsgFrame uint8 = 0x01 // JPEG frame

	// Remote execution (interactive shell / exec)
	MsgData         uint8 = 0x10 // stdin/stdout/stderr bytes
	MsgResize       uint8 = 0x11 // terminal resize  [rows uint16 BE][cols uint16 BE]
	MsgCmdRun       uint8 = 0x12 // run a command    [NUL-terminated command string]
	MsgCmdExit      uint8 = 0x13 // command finished [exit-code uint32 BE]
	MsgCmdReady     uint8 = 0x14 // server ready for commands (sent after connect)
	MsgSysInfo      uint8 = 0x15 // OS/shell info [key=value\n...]
	MsgCmdInterrupt uint8 = 0x16 // client → server: kill running command (Ctrl+C)
	MsgCwd          uint8 = 0x17 // server → client: current working directory

	// File transfer
	MsgFileHeader uint8 = 0x20 // start of file    [uint32 name-len][name][uint64 size BE]
	MsgFileData   uint8 = 0x21 // file chunk
	MsgFileDone   uint8 = 0x22 // file complete (payload: optional 32-byte SHA-256)
	MsgFileAck    uint8 = 0x23 // receiver acknowledges file done
	MsgFileError  uint8 = 0x24 // transfer error   [error string]
)

// ── Framing constants ────────────────────────────────────────────────────────

// Payload size limits. ReadPacket rejects a frame whose declared length
// exceeds the limit for its type, so a peer cannot make the receiver allocate
// or buffer arbitrary amounts.
const (
	// MaxControlPayload bounds every frame type not listed below (commands,
	// relay text, file chunks, headers, resize, ...).
	MaxControlPayload = 1 << 20 // 1 MiB
	// MaxFramePayload bounds a MsgFrame (one JPEG screen frame).
	MaxFramePayload = 16 << 20 // 16 MiB
	// MaxPayload is the largest limit of any type.
	MaxPayload = MaxFramePayload
)

// MaxPayloadFor returns the payload limit for a frame type.
func MaxPayloadFor(msgType uint8) uint32 {
	if msgType == MsgFrame {
		return MaxFramePayload
	}
	return MaxControlPayload
}

// readChunk is how much ReadPacket grows its buffer per step, so memory use
// tracks bytes actually received rather than the length the peer claims.
const readChunk = 64 << 10

const headerSize = 5 // 1 type + 4 length

// ── SendPacket / ReadPacket ──────────────────────────────────────────────────

// SendPacket writes one frame as a single Write call (minimises syscalls).
func SendPacket(w io.Writer, msgType uint8, data []byte) error {
	buf := make([]byte, headerSize+len(data))
	buf[0] = msgType
	binary.BigEndian.PutUint32(buf[1:], uint32(len(data)))
	copy(buf[headerSize:], data)
	_, err := w.Write(buf)
	return err
}

// ReadPacket reads exactly one frame from r and returns type + payload.
func ReadPacket(r io.Reader) (uint8, []byte, error) {
	var hdr [headerSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	msgType := hdr[0]
	length := binary.BigEndian.Uint32(hdr[1:])
	if limit := MaxPayloadFor(msgType); length > limit {
		return 0, nil, fmt.Errorf("payload too large: %d (max %d for type 0x%02x)", length, limit, msgType)
	}
	if length <= readChunk {
		payload := make([]byte, length)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		return msgType, payload, nil
	}
	var buf bytes.Buffer
	if _, err := io.CopyN(&buf, r, int64(length)); err != nil {
		if err == io.EOF {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	payload := buf.Bytes()
	return msgType, payload, nil
}

// ── Helpers for structured payloads ─────────────────────────────────────────

// EncodeResize encodes a terminal resize event.
func EncodeResize(rows, cols uint16) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint16(b[0:], rows)
	binary.BigEndian.PutUint16(b[2:], cols)
	return b
}

// DecodeResize decodes a MsgResize payload.
func DecodeResize(p []byte) (rows, cols uint16, err error) {
	if len(p) < 4 {
		return 0, 0, fmt.Errorf("resize payload too short")
	}
	return binary.BigEndian.Uint16(p[0:]), binary.BigEndian.Uint16(p[2:]), nil
}

// EncodeExitCode encodes a command exit code for MsgCmdExit.
func EncodeExitCode(code int) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, uint32(code))
	return b
}

// DecodeExitCode decodes a MsgCmdExit payload.
func DecodeExitCode(p []byte) int {
	if len(p) < 4 {
		return -1
	}
	return int(binary.BigEndian.Uint32(p))
}

// EncodeFileHeader encodes name + size for MsgFileHeader.
func EncodeFileHeader(name string, size uint64) []byte {
	nb := []byte(name)
	buf := make([]byte, 4+len(nb)+8)
	binary.BigEndian.PutUint32(buf[0:], uint32(len(nb)))
	copy(buf[4:], nb)
	binary.BigEndian.PutUint64(buf[4+len(nb):], size)
	return buf
}

// DecodeFileHeader decodes a MsgFileHeader payload.
func DecodeFileHeader(p []byte) (name string, size uint64, err error) {
	if len(p) < 4 {
		return "", 0, fmt.Errorf("file header too short")
	}
	// uint64 arithmetic: int(uint32) + 12 overflows on 32-bit platforms.
	nameLen := uint64(binary.BigEndian.Uint32(p[0:]))
	if uint64(len(p)) < 4+nameLen+8 {
		return "", 0, fmt.Errorf("file header truncated")
	}
	end := 4 + int(nameLen)
	name = string(p[4:end])
	size = binary.BigEndian.Uint64(p[end:])
	return name, size, nil
}
