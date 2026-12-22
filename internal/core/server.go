// Package core contains the listener (Server) and dialer (Client) logic.
package core

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/prem0x01/ncCmdExe/internal/protocol"
	"github.com/prem0x01/ncCmdExe/internal/stream"
)

// ── styles ────────────────────────────────────────────────────────────────────

// The terminal's own colours (1 red, 2 green, 3 yellow, 6 cyan): its theme makes
// them readable on whatever background it has.
var (
	serverStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	srvInfo     = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	srvWarn     = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Bold(true)
	srvErr      = lipgloss.NewStyle().Foreground(lipgloss.Color("1")).Bold(true)
)

// ── Server ────────────────────────────────────────────────────────────────────

// Server holds all configuration for a listener.
type Server struct {
	port        int
	udp         bool
	execute     string // single command to run on connect (-e)
	shell       bool   // interactive bind shell (-s)
	keepAlive   bool
	once        bool // exit after the first connection is handled (--once)
	maxConns    int  // simultaneous connection cap, 0 = unlimited
	streaming   bool // screen stream (--stream)
	execMode    bool // framed exec REPL (--exec-mode)
	remoteShell bool // full PTY remote-shell with OS handshake (--tty)
	captureOpts stream.CaptureOptions
	sec         Security
	tlsCfg      *tls.Config
	guard       *authGuard // lockout after repeated PSK failures
	onReady     func(fingerprint string)
	shutdownNow bool
	idle        time.Duration
	family      string // "", "4" or "6"
	unixPath    string
}

// NewServer creates a Server from cfg.
func NewServer(cfg ServerConfig) *Server {
	return &Server{
		port:        cfg.Port,
		udp:         cfg.UDP,
		execute:     cfg.Command,
		shell:       cfg.Mode == ModeShell,
		keepAlive:   cfg.KeepAlive,
		once:        cfg.Once,
		maxConns:    cfg.MaxConns,
		streaming:   cfg.Mode == ModeStream,
		execMode:    cfg.Mode == ModeExecREPL,
		remoteShell: cfg.Mode == ModeTTY,
		captureOpts: cfg.Capture,
		sec:         cfg.Security,
		onReady:     cfg.OnReady,
		shutdownNow: cfg.ShutdownNow,
		idle:        cfg.Idle,
		family:      cfg.Family,
		unixPath:    cfg.UnixPath,
		guard:       newAuthGuard(5, 5*time.Minute, 5*time.Minute),
	}
}

// Start begins listening and blocks until SIGINT/SIGTERM.
func (s *Server) Start() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	bind, defaulted := s.bindHost()
	if defaulted && s.onReady == nil && s.unixPath == "" {
		status(srvInfo.Render("Command-running mode: listening on loopback only. Use --bind <addr> (e.g. 0.0.0.0) to accept remote connections."))
	}
	addr := net.JoinHostPort(bind, strconv.Itoa(s.port))
	if s.udp {
		s.startUDP(ctx, addr)
		return
	}

	fingerprint := ""
	if s.sec.TLS {
		cfg, fp, err := s.sec.serverTLSConfig()
		if err != nil {
			log.Fatalf("tls: %v", err)
		}
		s.tlsCfg, fingerprint = cfg, fp
		if s.onReady == nil {
			status(srvInfo.Render("TLS enabled. Certificate SHA-256: " + fp))
			status(srvInfo.Render("Clients can verify it with --pin " + fp))
		}
	}
	if s.dangerousMode() && s.sec.PSK == "" {
		status(srvWarn.Render("WARNING: this mode gives the peer command execution and no --psk is set; anyone who can reach the port gets a shell."))
	}
	if s.dangerousMode() && !s.sec.TLS {
		status(srvWarn.Render("WARNING: traffic is not encrypted (use --tls)."))
	}

	lc := net.ListenConfig{Control: setReusePort}
	proto, network := "tcp", "tcp"+s.family
	if s.unixPath != "" {
		lc.Control = nil // SO_REUSEPORT is for ports
		proto, network, addr = "unix", "unix", s.unixPath
	}
	listener, err := lc.Listen(ctx, network, addr)
	if err != nil {
		log.Fatalf("listen %s: %v", addr, err)
	}
	defer listener.Close()
	if s.unixPath != "" && s.dangerousMode() {
		// The file's permissions decide who gets to run commands.
		if err := os.Chmod(s.unixPath, 0o600); err != nil {
			log.Fatalf("listen %s: %v", addr, err) //nolint:gocritic // exiting anyway
		}
	}

	if s.onReady != nil {
		s.onReady(fingerprint)
	} else {
		status(serverStyle.Render(fmt.Sprintf("Listening on %s://%s  [%s]", proto, addr, s.activeMode())))
		status(srvInfo.Render("Waiting for connections… Ctrl+C to stop."))
	}

	go func() { <-ctx.Done(); listener.Close() }()

	var slots chan struct{}
	if s.maxConns > 0 && !s.once {
		slots = make(chan struct{}, s.maxConns)
	}

	for {
		conn, err := listener.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				status(srvInfo.Render("Shutting down."))
				return
			default:
				log.Printf("accept: %v", err)
				continue
			}
		}
		from := conn.RemoteAddr().String()
		if s.unixPath != "" {
			from = "a program on this computer"
		}
		status(serverStyle.Render("↳ connection from " + from))
		if s.once {
			if s.tlsCfg == nil && s.sec.PSK == "" {
				// Nobody can be rejected, so this is the one session. Stop
				// listening, so that others are refused instead of left hanging.
				listener.Close()
			}
			// Handle synchronously, then exit — but only once a peer got past
			// the TLS/PSK handshake, so a scanner or a wrong key cannot
			// consume the one-shot listener.
			if s.handleConnection(ctx, conn) {
				return
			}
			continue
		}
		if slots == nil {
			go s.handleConnection(ctx, conn)
			continue
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				s.handleConnection(ctx, conn)
			}()
		default:
			status(srvWarn.Render(fmt.Sprintf("✗ %s refused: --max-conns %d reached", conn.RemoteAddr(), s.maxConns)))
			conn.Close()
		}
	}
}

// bindHost returns the host to listen on. An empty --bind means all
// interfaces, except in command-running modes where it defaults to loopback
// (defaulted is true then) unless Security.BindAll opts out.
func (s *Server) bindHost() (host string, defaulted bool) {
	if s.sec.Bind == "" && s.dangerousMode() && !s.sec.BindAll {
		if s.family == "6" {
			return "::1", true
		}
		return "127.0.0.1", true
	}
	return s.sec.Bind, false
}

// dangerousMode reports whether a connected peer can run commands.
func (s *Server) dangerousMode() bool {
	return s.remoteShell || s.execMode || s.shell || s.execute != ""
}

// activeMode returns a short human-readable mode label.
func (s *Server) activeMode() string {
	switch {
	case s.remoteShell:
		return "remote-shell (PTY)"
	case s.streaming:
		return "screen-stream"
	case s.execMode:
		return "exec-repl"
	case s.shell:
		return "bind-shell (PTY)"
	case s.execute != "":
		return fmt.Sprintf("exec: %s", s.execute)
	default:
		return "relay"
	}
}

// ── UDP listener ──────────────────────────────────────────────────────────────

func (s *Server) startUDP(ctx context.Context, addr string) {
	pc, err := net.ListenPacket("udp"+s.family, addr)
	if err != nil {
		log.Fatalf("udp listen %s: %v", addr, err)
	}
	defer pc.Close()

	status(serverStyle.Render(fmt.Sprintf("Listening on udp://%s", addr)))
	go func() { <-ctx.Done(); pc.Close() }()

	if s.once && s.execute == "" {
		conn, err := acceptUDP(pc)
		if err != nil {
			if ctx.Err() == nil {
				log.Printf("udp read: %v", err)
			}
			return
		}
		status(serverStyle.Render(fmt.Sprintf("↳ datagrams from %s", conn.RemoteAddr())))
		relayStdio(ctx, conn, false, 0, s.idle)
		return
	}

	lastPeer := ""
	buf := make([]byte, 64*1024)
	for {
		n, raddr, err := pc.ReadFrom(buf)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			default:
				log.Printf("udp read: %v", err)
				continue
			}
		}
		data := make([]byte, n)
		copy(data, buf[:n])
		if s.execute != "" {
			out := runCommand(s.execute)
			pc.WriteTo(out, raddr) //nolint:errcheck
		} else {
			// Data goes to stdout untouched; who sent it goes to stderr.
			if from := raddr.String(); from != lastPeer {
				lastPeer = from
				status(serverStyle.Render("↳ datagrams from " + from))
			}
			os.Stdout.Write(data) //nolint:errcheck
		}
	}
}

// ── TCP connection dispatcher ─────────────────────────────────────────────────

// handleConnection serves one peer. It returns false if the peer was rejected
// by the TLS/PSK handshake and true once the session actually ran.
func (s *Server) handleConnection(ctx context.Context, conn net.Conn) bool {
	defer conn.Close()
	// Ctrl+C must end a running session too, not only the wait for one.
	defer context.AfterFunc(ctx, func() { conn.Close() })()

	if s.keepAlive {
		if tcp, ok := conn.(*net.TCPConn); ok {
			tcp.SetKeepAlive(true)
			tcp.SetKeepAlivePeriod(30 * time.Second)
		}
	}
	setNoDelay(conn)

	if s.tlsCfg != nil || s.sec.PSK != "" {
		host := hostOf(conn.RemoteAddr())
		if s.sec.PSK != "" && s.guard != nil && s.guard.blocked(host) {
			status(srvWarn.Render(fmt.Sprintf("✗ %s refused: locked out after repeated failed passwords", host)))
			return false
		}
		secured, err := s.sec.serverHandshake(conn, s.tlsCfg)
		if err != nil {
			status(srvWarn.Render(fmt.Sprintf("✗ %s rejected: %v", conn.RemoteAddr(), err)))
			if s.guard != nil && errors.Is(err, errAuthFailed) && s.guard.fail(host) {
				status(srvWarn.Render(fmt.Sprintf("✗ %s locked out for 5 minutes", host)))
			}
			return false
		}
		if s.guard != nil {
			s.guard.succeed(host)
		}
		conn = secured
	}

	switch {
	case s.remoteShell:
		remoteShellServer(conn) // full PTY + OS handshake
	case s.streaming:
		s.streamScreen(ctx, conn)
	case s.execMode:
		remoteExecServer(conn) // framed exec REPL
	case s.shell:
		spawnShellPTY(conn) // PTY-backed interactive shell
	case s.execute != "":
		s.executeCommand(conn, s.execute) // single fixed command
	default:
		relayStdio(ctx, conn, s.shutdownNow, 0, s.idle) // plain relay
	}
	return true
}

// ── screen streaming ──────────────────────────────────────────────────────────

// streamScreen pipelines capture → send with a 1-deep channel so the sender
// always ships the freshest frame and the encoder is never network-blocked.
func (s *Server) streamScreen(ctx context.Context, conn net.Conn) {
	status(srvInfo.Render("Screen streaming → sending frames…"))

	src, err := stream.NewSource(ctx, s.captureOpts)
	if err != nil {
		status(srvWarn.Render(fmt.Sprintf("stream: %v", err)))
		return
	}
	defer src.Close()
	s.sendFrames(ctx, conn, src)
}

// sendFrames ships frames from src until the peer leaves, the source ends or
// ctx is cancelled. The capture goroutine has stopped by the time it returns.
func (s *Server) sendFrames(ctx context.Context, conn net.Conn, src stream.Source) {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()

	frameCh := make(chan []byte, 1)

	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(frameCh)
		errCount := 0
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			frame, err := src.Next(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				if errors.Is(err, stream.ErrSourceEnded) {
					status(srvWarn.Render(fmt.Sprintf("stream: %v", err)))
					return
				}
				errCount++
				sleep := time.Duration(float64(50*time.Millisecond) * math.Pow(2, float64(errCount-1)))
				if sleep > 2*time.Second {
					sleep = 2 * time.Second
				}
				if errCount == 1 {
					status(srvWarn.Render(fmt.Sprintf("capture: %v", err)))
				}
				select {
				case <-time.After(sleep):
				case <-ctx.Done():
				}
				continue
			}
			errCount = 0

			select {
			case frameCh <- frame:
			default:
				select {
				case <-frameCh:
				default:
				}
				frameCh <- frame
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frameCh:
			if !ok {
				return
			}
			if err := protocol.SendPacket(conn, protocol.MsgFrame, frame); err != nil {
				status(srvInfo.Render("Stream client disconnected."))
				return
			}
		}
	}
}

// ── single-command execution ──────────────────────────────────────────────────

// executeCommand runs one fixed command, wiring the connection as its I/O.
// This is the classic netcat -e behaviour; no framing is used.
func (s *Server) executeCommand(conn net.Conn, command string) {
	parts, err := splitArgs(command)
	if err == nil && len(parts) == 0 {
		err = errEmptyCommand
	}
	if err != nil {
		fmt.Fprintf(conn, "[error] bad command: %v\n", err)
		return
	}
	cmd := exec.Command(parts[0], parts[1:]...)
	cmd.Env = cleanEnv()
	cmd.Stdout = NewFlusher(conn)
	cmd.Stderr = NewFlusher(conn)
	// Not cmd.Stdin = conn: Run would then wait for the peer to hang up even
	// after the command has finished.
	stdin, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		go func() {
			io.Copy(stdin, conn) //nolint:errcheck
			stdin.Close()
		}()
		err = cmd.Wait()
	}
	if err != nil {
		fmt.Fprintf(conn, "[error] %v\n", err)
	}
}

// ── helpers ───────────────────────────────────────────────────────────────────

func runCommand(command string) []byte {
	parts, err := splitArgs(command)
	if err == nil && len(parts) == 0 {
		err = errEmptyCommand
	}
	if err != nil {
		return []byte(fmt.Sprintf("[error] bad command: %v\n", err))
	}
	out, err := exec.Command(parts[0], parts[1:]...).CombinedOutput()
	if err != nil {
		out = append(out, fmt.Sprintf("\n[error] %v\n", err)...)
	}
	return out
}

func defaultShell() (string, []string) {
	if runtime.GOOS == "windows" {
		if sh := os.Getenv("COMSPEC"); sh != "" {
			return sh, nil
		}
		return "cmd.exe", nil
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh, []string{"-i"}
	}
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash", []string{"-i"}
	}
	return "/bin/sh", []string{"-i"}
}

func setNoDelay(conn net.Conn) {
	if tc, ok := conn.(*net.TCPConn); ok {
		tc.SetNoDelay(true) //nolint:errcheck
	}
}

// ── Flusher ───────────────────────────────────────────────────────────────────

type Flusher struct{ w *bufio.Writer }

func NewFlusher(w io.Writer) *Flusher {
	return &Flusher{w: bufio.NewWriterSize(w, 4*1024)}
}

func (f *Flusher) Write(b []byte) (int, error) {
	n, err := f.w.Write(b)
	if err != nil {
		return n, err
	}
	return n, f.w.Flush()
}
