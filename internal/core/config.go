package core

import (
	"fmt"
	"time"

	"github.com/prem0x01/ncCmdExe/internal/stream"
)

// Mode is what a connection is used for. Exactly one mode is active per
// process; ModeRelay is the classic netcat stdin/stdout relay.
type Mode int

const (
	ModeRelay    Mode = iota // plain relay (default)
	ModeExecute              // run one fixed command per connection (-e)
	ModeShell                // interactive bind shell (-s)
	ModeExecREPL             // framed exec REPL (--exec-mode)
	ModeTTY                  // PTY remote shell (--tty)
	ModeStream               // screen stream (--stream)
)

func (m Mode) String() string {
	switch m {
	case ModeRelay:
		return "relay"
	case ModeExecute:
		return "execute"
	case ModeShell:
		return "shell"
	case ModeExecREPL:
		return "exec-mode"
	case ModeTTY:
		return "tty"
	case ModeStream:
		return "stream"
	}
	return fmt.Sprintf("Mode(%d)", int(m))
}

// ServerConfig configures a listener.
type ServerConfig struct {
	Port      int
	UDP       bool
	KeepAlive bool
	Once      bool // exit after the first connection is handled (--once)
	MaxConns  int  // cap on simultaneous connections; 0 = unlimited (--max-conns)
	Mode      Mode
	Command   string // ModeExecute: the command to run
	Capture   stream.CaptureOptions
	// ShutdownNow: ModeRelay, tell the peer at once when stdin ends (-N).
	ShutdownNow bool
	Idle        time.Duration // ModeRelay: end a session after this much silence (-w)
	Family      string        // "4" or "6" to allow only that IP version
	UnixPath    string        // listen on this Unix socket instead of a port (-U)
	Security    Security

	// OnReady, if set, is called once the TCP listener is up, in place of the
	// default start-up messages. fingerprint is "" without TLS.
	OnReady func(fingerprint string)
}

// ClientConfig configures an outgoing connection.
type ClientConfig struct {
	Host      string
	Port      int
	UDP       bool
	Timeout   int // seconds
	KeepAlive bool
	Retries   int // extra dial attempts after the first, with exponential backoff
	Mode      Mode
	SendFile  string // local path to upload after connecting
	RecvFile  bool   // receive a file from the server
	// ShutdownNow: ModeRelay, tell the peer at once when stdin ends (-N).
	ShutdownNow bool
	Idle        time.Duration // ModeRelay: end the session after this much silence (-w)
	Family      string        // "4" or "6" to allow only that IP version
	UnixPath    string        // connect to this Unix socket instead of Host:Port (-U)
	Proxy       Proxy
	Security    Security
}
