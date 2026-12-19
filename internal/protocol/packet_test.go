package protocol

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSendReadPacketRoundTrip(t *testing.T) {
	cases := []struct {
		name    string
		msgType uint8
		payload []byte
	}{
		{"empty payload", MsgCmdReady, nil},
		{"text payload", MsgData, []byte("hello world")},
		{"binary payload", MsgFrame, []byte{0x00, 0xff, 0x10, 0x00, 0x00}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := SendPacket(&buf, tc.msgType, tc.payload); err != nil {
				t.Fatalf("SendPacket: %v", err)
			}

			gotType, gotPayload, err := ReadPacket(&buf)
			if err != nil {
				t.Fatalf("ReadPacket: %v", err)
			}
			if gotType != tc.msgType {
				t.Errorf("type = %#x, want %#x", gotType, tc.msgType)
			}
			if !bytes.Equal(gotPayload, tc.payload) && !(len(gotPayload) == 0 && len(tc.payload) == 0) {
				t.Errorf("payload = %v, want %v", gotPayload, tc.payload)
			}
		})
	}
}

func TestReadPacketMultipleFrames(t *testing.T) {
	var buf bytes.Buffer
	SendPacket(&buf, MsgData, []byte("first"))     //nolint:errcheck
	SendPacket(&buf, MsgCmdExit, []byte("second")) //nolint:errcheck

	typ1, p1, err := ReadPacket(&buf)
	if err != nil || typ1 != MsgData || string(p1) != "first" {
		t.Fatalf("first frame = (%v, %q, %v), want (MsgData, first, nil)", typ1, p1, err)
	}
	typ2, p2, err := ReadPacket(&buf)
	if err != nil || typ2 != MsgCmdExit || string(p2) != "second" {
		t.Fatalf("second frame = (%v, %q, %v), want (MsgCmdExit, second, nil)", typ2, p2, err)
	}
}

func TestReadPacketRejectsOversizedPayload(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteByte(MsgData)
	// length field claims more than MaxPayload without supplying the bytes.
	oversized := []byte{0xff, 0xff, 0xff, 0xff}
	buf.Write(oversized)

	_, _, err := ReadPacket(&buf)
	if err == nil {
		t.Fatal("expected error for oversized payload, got nil")
	}
	if !strings.Contains(err.Error(), "too large") {
		t.Errorf("error = %v, want mention of payload too large", err)
	}
}

func TestReadPacketTruncatedHeader(t *testing.T) {
	buf := bytes.NewBuffer([]byte{MsgData, 0x00}) // header needs 5 bytes total
	_, _, err := ReadPacket(buf)
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("err = %v, want io.ErrUnexpectedEOF", err)
	}
}

func TestReadPacketTruncatedPayload(t *testing.T) {
	var buf bytes.Buffer
	SendPacket(&buf, MsgData, []byte("hello")) //nolint:errcheck
	truncated := bytes.NewReader(buf.Bytes()[:6])
	_, _, err := ReadPacket(truncated)
	if err == nil {
		t.Fatal("expected error reading truncated payload, got nil")
	}
}

func TestEncodeDecodeResize(t *testing.T) {
	b := EncodeResize(24, 80)
	rows, cols, err := DecodeResize(b)
	if err != nil {
		t.Fatalf("DecodeResize: %v", err)
	}
	if rows != 24 || cols != 80 {
		t.Errorf("rows,cols = %d,%d, want 24,80", rows, cols)
	}
}

func TestDecodeResizeTooShort(t *testing.T) {
	if _, _, err := DecodeResize([]byte{0x01}); err == nil {
		t.Fatal("expected error for short resize payload, got nil")
	}
}

func TestEncodeDecodeExitCode(t *testing.T) {
	for _, code := range []int{0, 1, 130, 255} {
		got := DecodeExitCode(EncodeExitCode(code))
		if got != code {
			t.Errorf("DecodeExitCode(EncodeExitCode(%d)) = %d", code, got)
		}
	}
}

func TestDecodeExitCodeTooShort(t *testing.T) {
	if got := DecodeExitCode([]byte{0x00, 0x01}); got != -1 {
		t.Errorf("DecodeExitCode(short) = %d, want -1", got)
	}
}

func TestEncodeDecodeFileHeader(t *testing.T) {
	hdr := EncodeFileHeader("report.csv", 123456)
	name, size, err := DecodeFileHeader(hdr)
	if err != nil {
		t.Fatalf("DecodeFileHeader: %v", err)
	}
	if name != "report.csv" || size != 123456 {
		t.Errorf("name,size = %q,%d, want report.csv,123456", name, size)
	}
}

func TestDecodeFileHeaderTruncated(t *testing.T) {
	hdr := EncodeFileHeader("name", 10)
	if _, _, err := DecodeFileHeader(hdr[:len(hdr)-4]); err == nil {
		t.Fatal("expected error for truncated file header, got nil")
	}
	if _, _, err := DecodeFileHeader([]byte{0x00}); err == nil {
		t.Fatal("expected error for too-short file header, got nil")
	}
}
