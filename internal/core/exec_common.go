package core

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

// remoteExecServer is the platform-independent dispatcher for exec mode.
//
// Architecture: a single background reader goroutine owns the connection for
// reading. It routes MsgCmdInterrupt to interruptCh and everything else to
// incoming. This means interrupt messages are processed even while a command
// is blocking inside runSingleCommand — the interrupt watcher cancels the
// command's context, which kills the process group.
// pkt is a typed packet that the reader goroutine passes through the
// incoming channel in remoteExecServer. It is package-level so that
// chanPacketSource can reference its type.
type pkt struct {
	typ     uint8
	payload []byte
}

func remoteExecServer(conn net.Conn) {
	cwd, err := os.Getwd()
	if err != nil {
		cwd = "/"
	}

	protocol.SendPacket(conn, protocol.MsgCmdReady, []byte("ncCmdExe exec server ready\n")) //nolint:errcheck
	protocol.SendPacket(conn, protocol.MsgCwd, []byte(cwd))                                 //nolint:errcheck

	incoming := make(chan pkt, 8)
	interruptCh := make(chan struct{}, 1)

	// Single reader — routes interrupts separately so they're never queued
	// behind a pending MsgCmdRun while a command is already running.
	go func() {
		defer close(interruptCh)
		defer close(incoming)
		for {
			typ, payload, err := protocol.ReadPacket(conn)
			if err != nil {
				return
			}
			if typ == protocol.MsgCmdInterrupt {
				select {
				case interruptCh <- struct{}{}:
				default:
				}
				continue
			}
			incoming <- pkt{typ, payload}
		}
	}()

	var (
		mu     sync.Mutex
		cancel context.CancelFunc
	)
	setCancel := func(c context.CancelFunc) { mu.Lock(); cancel = c; mu.Unlock() }
	interrupt := func() {
		mu.Lock()
		if cancel != nil {
			cancel()
			cancel = nil
		}
		mu.Unlock()
	}

	// Interrupt watcher — exits when interruptCh is closed (connection gone).
	go func() {
		for range interruptCh {
			interrupt()
		}
	}()

	for m := range incoming {
		switch m.typ {
		case protocol.MsgCmdRun:
			command := strings.TrimSpace(string(m.payload))
			if command == "" {
				continue
			}

			// Built-in: client requests a file from the server.
			if after, found := strings.CutPrefix(command, "__ncCmdExe_sendfile__ "); found {
				if err := sendFile(conn, strings.TrimSpace(after)); err != nil {
					protocol.SendPacket(conn, protocol.MsgData, []byte("error: "+err.Error()+"\n")) //nolint:errcheck
				}
				protocol.SendPacket(conn, protocol.MsgCmdExit, protocol.EncodeExitCode(0)) //nolint:errcheck
				protocol.SendPacket(conn, protocol.MsgCwd, []byte(cwd))                    //nolint:errcheck
				continue
			}

			ctx, c := context.WithCancel(context.Background())
			setCancel(c)

			newCwd := runSingleCommand(ctx, conn, command, cwd)
			cwd = newCwd

			setCancel(nil)
			c() // release context resources

			protocol.SendPacket(conn, protocol.MsgCwd, []byte(cwd)) //nolint:errcheck

		case protocol.MsgFileHeader:
			name, size, err := protocol.DecodeFileHeader(m.payload)
			if err == nil {
				// The reader goroutine already consumed the file data/done
				// frames from conn into the incoming channel. Use a
				// chanPacketSource so receiveFileBody reads from the channel
				// rather than conn directly (which would deadlock).
				receiveUpload(conn, name, size, &chanPacketSource{ch: incoming})
			}
		}
	}

	interrupt() // kill any command still running when connection drops
}

// parseCD resolves a `cd` command against cwd and returns the target directory.
// Returns ("", false) if the command is not a cd.
func parseCD(command, cwd string) (string, bool) {
	trimmed := strings.TrimSpace(command)
	if trimmed != "cd" && !strings.HasPrefix(trimmed, "cd ") && !strings.HasPrefix(trimmed, "cd\t") {
		return "", false
	}
	arg := strings.TrimSpace(trimmed[2:])

	if arg == "" || arg == "~" {
		home, err := os.UserHomeDir()
		if err != nil {
			return cwd, true
		}
		return home, true
	}

	// ~/... expansion
	if strings.HasPrefix(arg, "~/") || strings.HasPrefix(arg, "~\\") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Clean(filepath.Join(home, arg[2:])), true
		}
	}

	if filepath.IsAbs(arg) {
		return filepath.Clean(arg), true
	}
	return filepath.Clean(filepath.Join(cwd, arg)), true
}

// envWithCwd returns a sanitised environment with PWD set to cwd.
func envWithCwd(cwd string) []string {
	env := cleanEnv()
	for i, e := range env {
		if strings.HasPrefix(e, "PWD=") {
			env[i] = "PWD=" + cwd
			return env
		}
	}
	return append(env, "PWD="+cwd)
}

var errEmptyCommand = errors.New("empty command")

// splitArgs splits a shell-like command string into a slice of arguments,
// honouring single and double quotes. It is not a full POSIX shell parser —
// it handles the common cases for -e "cmd arg1 arg2" and
// -e "sh -c 'a b c'" without requiring a CGO dependency.
//
// Rules:
//   - Tokens are separated by unquoted whitespace.
//   - 'single-quoted' text is literal (no escapes).
//   - "double-quoted" text honours \" and \\ but nothing else.
//   - Unclosed quotes return an error.
func splitArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inSingle, inDouble := false, false
	started := false // a token is in progress, even if empty ("" or '')

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
		case inDouble:
			if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
				cur.WriteByte(s[i])
			} else if c == '"' {
				inDouble = false
			} else {
				cur.WriteByte(c)
			}
		case c == '\'':
			inSingle = true
			started = true
		case c == '"':
			inDouble = true
			started = true
		case c == ' ' || c == '\t':
			if started {
				args = append(args, cur.String())
				cur.Reset()
				started = false
			}
		default:
			cur.WriteByte(c)
			started = true
		}
	}

	if inSingle {
		return nil, fmt.Errorf("unclosed single quote in command")
	}
	if inDouble {
		return nil, fmt.Errorf("unclosed double quote in command")
	}
	if started {
		args = append(args, cur.String())
	}
	return args, nil
}

// safeDestPath maps a peer-supplied file name to a path inside dir. Only the
// final path element of name is used, so "../../x", "/etc/passwd" and
// "..\\x" cannot escape dir. Names that reduce to nothing are rejected.
func safeDestPath(dir, name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		name = name[i+1:]
	}
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return "", fmt.Errorf("invalid file name")
	}
	return filepath.Join(dir, name), nil
}

// drainFile consumes frames up to and including MsgFileDone so a rejected
// transfer does not leave file data on the wire to desync later reads.
func drainFile(conn net.Conn) {
	for {
		typ, _, err := protocol.ReadPacket(conn)
		if err != nil || typ == protocol.MsgFileDone || typ == protocol.MsgFileError {
			return
		}
	}
}

// packetSource is anything that can yield (msgType, payload, error) triples.
// net.Conn (via protocol.ReadPacket) and chanPacketSource both satisfy it.
type packetSource interface {
	readPacket() (uint8, []byte, error)
}

// connSource wraps a net.Conn to satisfy packetSource.
type connSource struct{ c net.Conn }

func (s *connSource) readPacket() (uint8, []byte, error) { return protocol.ReadPacket(s.c) }

// chanPacketSource replays frames that the reader goroutine already read from
// the connection and queued in the incoming channel. Used for uploads in
// exec-REPL mode so receiveFileBody does not read directly from conn
// (which would deadlock because the goroutine already consumed those frames).
type chanPacketSource struct{ ch <-chan pkt }

func (s *chanPacketSource) readPacket() (uint8, []byte, error) {
	f, ok := <-s.ch
	if !ok {
		return 0, nil, fmt.Errorf("connection closed")
	}
	return f.typ, f.payload, nil
}

// receiveFileBody copies MsgFileData frames into w until MsgFileDone, then
// verifies the SHA-256 the sender attached to the Done frame. It never
// writes more than size bytes: a peer that sends past its declared size fails
// the transfer, and the remaining frames are still consumed so the stream
// stays in sync. It also fails when fewer than size bytes arrive. It returns
// the number of bytes written.
func receiveFileBody(src packetSource, w io.Writer, size uint64) (uint64, error) {
	var received uint64
	var failure error
	sum := sha256.New()
	for {
		typ, payload, err := src.readPacket()
		if err != nil {
			return received, err
		}
		switch typ {
		case protocol.MsgFileData:
			if failure != nil {
				continue
			}
			if uint64(len(payload)) > size-received {
				failure = fmt.Errorf("peer sent more than the declared %d bytes", size)
				continue
			}
			if _, err := w.Write(payload); err != nil {
				failure = err
				continue
			}
			sum.Write(payload)
			received += uint64(len(payload))
		case protocol.MsgFileDone:
			if failure != nil {
				return received, failure
			}
			if received != size {
				return received, fmt.Errorf("incomplete transfer: got %d bytes, expected %d", received, size)
			}
			// Senders put the SHA-256 of the file in the Done payload. An
			// empty payload (older peers) skips the check.
			if len(payload) == sha256.Size && subtle.ConstantTimeCompare(payload, sum.Sum(nil)) != 1 {
				return received, fmt.Errorf("checksum mismatch: file corrupted in transit")
			}
			return received, nil
		case protocol.MsgFileError:
			return received, fmt.Errorf("remote error: %s", string(payload))
		}
	}
}

// sendFile transfers a local file to the remote via the framed protocol.
func sendFile(conn net.Conn, localPath string) error {
	return sendFileP(conn, localPath, true)
}

// sendFileP is sendFile with an optional progress meter. The SHA-256 of the
// data sent travels in the MsgFileDone payload so the receiver can verify it.
func sendFileP(conn net.Conn, localPath string, showProgress bool) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", localPath, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat %s: %w", localPath, err)
	}

	// Send header.
	hdr := protocol.EncodeFileHeader(info.Name(), uint64(info.Size()))
	if err := protocol.SendPacket(conn, protocol.MsgFileHeader, hdr); err != nil {
		return err
	}

	// Stream chunks.
	var prog *progress
	if showProgress {
		prog = newProgress("sending", uint64(info.Size()))
	}
	sum := sha256.New()
	buf := make([]byte, 32*1024)
	for {
		n, err := f.Read(buf)
		if n > 0 {
			if e := protocol.SendPacket(conn, protocol.MsgFileData, buf[:n]); e != nil {
				if prog != nil {
					prog.abort()
				}
				return e
			}
			sum.Write(buf[:n])
			if prog != nil {
				prog.add(n)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("read: %w", err)
		}
	}

	if prog != nil {
		prog.finish()
	}
	// Signal completion, carrying the checksum.
	return protocol.SendPacket(conn, protocol.MsgFileDone, sum.Sum(nil))
}

// recvFile receives a file sent by sendFile and writes it to destDir.
func recvFile(conn net.Conn, destDir string) (string, error) {
	// First packet must be MsgFileHeader.
	msgType, payload, err := protocol.ReadPacket(conn)
	if err != nil {
		return "", err
	}
	if msgType != protocol.MsgFileHeader {
		return "", fmt.Errorf("expected file header, got type %d", msgType)
	}
	name, size, err := protocol.DecodeFileHeader(payload)
	if err != nil {
		return "", err
	}

	destPath, err := incomingPath(destDir, name, size)
	if err != nil {
		drainFile(conn)
		return "", fmt.Errorf("rejected %q: %w", name, err)
	}
	out, err := os.Create(destPath)
	if err != nil {
		return "", fmt.Errorf("create %s: %w", destPath, err)
	}
	defer out.Close()

	prog := newProgress("receiving", size)
	if _, err := receiveFileBody(&connSource{conn}, prog.writer(out), size); err != nil {
		prog.abort()
		out.Close()
		os.Remove(destPath)
		return "", err
	}
	prog.finish()
	protocol.SendPacket(conn, protocol.MsgFileAck, nil) //nolint:errcheck
	return destPath, nil
}

// receiveUpload handles an incoming file from the client (already past the
// header). src is the frame source for the body — either a connSource (normal
// file transfer) or a chanPacketSource (exec REPL, where the reader goroutine
// already buffered the frames into the incoming channel).
func receiveUpload(conn net.Conn, name string, size uint64, src packetSource) {
	destPath, err := incomingPath(".", name, size)
	if err != nil {
		// Drain remaining frames through the same source so the caller's
		// stream stays in sync.
		for {
			typ, _, rerr := src.readPacket()
			if rerr != nil || typ == protocol.MsgFileDone || typ == protocol.MsgFileError {
				break
			}
		}
		protocol.SendPacket(conn, protocol.MsgFileError, []byte(err.Error())) //nolint:errcheck
		return
	}
	out, err := os.Create(destPath)
	if err != nil {
		for {
			typ, _, rerr := src.readPacket()
			if rerr != nil || typ == protocol.MsgFileDone || typ == protocol.MsgFileError {
				break
			}
		}
		protocol.SendPacket(conn, protocol.MsgFileError, []byte(err.Error())) //nolint:errcheck
		return
	}
	defer out.Close()

	if _, err := receiveFileBody(src, out, size); err != nil {
		out.Close()
		os.Remove(destPath)
		protocol.SendPacket(conn, protocol.MsgFileError, []byte(err.Error())) //nolint:errcheck
		return
	}
	protocol.SendPacket(conn, protocol.MsgFileAck, nil) //nolint:errcheck
}
