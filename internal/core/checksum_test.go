package core

import (
	"bytes"
	"crypto/sha256"
	"net"
	"strings"
	"testing"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

func sendBody(t *testing.T, conn net.Conn, data, donePayload []byte) {
	t.Helper()
	go func() {
		protocol.SendPacket(conn, protocol.MsgFileData, data)        //nolint:errcheck
		protocol.SendPacket(conn, protocol.MsgFileDone, donePayload) //nolint:errcheck
	}()
}

func TestReceiveFileBodyChecksum(t *testing.T) {
	data := []byte("hello checksum world")
	good := sha256.Sum256(data)
	bad := sha256.Sum256([]byte("something else"))

	cases := []struct {
		name    string
		done    []byte
		wantErr string
	}{
		{"matching hash", good[:], ""},
		{"no hash (legacy sender)", nil, ""},
		{"wrong hash", bad[:], "checksum mismatch"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			sendBody(t, b, data, tc.done)
			var buf bytes.Buffer
			_, err := receiveFileBody(&connSource{a}, &buf, uint64(len(data)))
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestHumanBytes(t *testing.T) {
	for in, want := range map[uint64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB"} {
		if got := humanBytes(in); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", in, got, want)
		}
	}
}
