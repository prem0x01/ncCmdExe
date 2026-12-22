package core

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/charmbracelet/lipgloss"
	"github.com/prem0x01/ncCmdExe/internal/protocol"
)

// shortPath replaces the home directory prefix with ~.
func shortPath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+"/") || strings.HasPrefix(p, home+"\\") {
		return "~" + p[len(home):]
	}
	return p
}

// ── styles ────────────────────────────────────────────────────────────────────

var (
	clientStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("#00BFFF")).Bold(true)
	cliInfo     = lipgloss.NewStyle().Foreground(lipgloss.Color("#87CEEB"))
	cliErr      = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF5f56")).Bold(true)
	cliPrompt   = lipgloss.NewStyle().Foreground(lipgloss.Color("#04B575")).Bold(true)
	cliExit     = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500"))
)

// ── Client ────────────────────────────────────────────────────────────────────

// Client holds connection parameters.
type Client struct {
	sec         Security
	host        string
	port        int
	udp         bool
	timeout     int
	retries     int
	keepAlive   bool
	streaming   bool   // receive MJPEG screen stream
	execMode    bool   // framed exec REPL
	remoteShell bool   // full PTY interactive shell (--tty)
	sendFile    string // local path to upload (empty = off)
	recvFile    bool   // receive a file from server
	shutdownNow bool
	idle        time.Duration
	family      string // "", "4" or "6"
	unixPath    string
	proxy       Proxy
}

// NewClient creates a Client from cfg.
func NewClient(cfg ClientConfig) *Client {
	return &Client{
		host:        cfg.Host,
		port:        cfg.Port,
		udp:         cfg.UDP,
		timeout:     cfg.Timeout,
		retries:     cfg.Retries,
		keepAlive:   cfg.KeepAlive,
		streaming:   cfg.Mode == ModeStream,
		execMode:    cfg.Mode == ModeExecREPL,
		remoteShell: cfg.Mode == ModeTTY,
		sendFile:    cfg.SendFile,
		recvFile:    cfg.RecvFile,
		shutdownNow: cfg.ShutdownNow,
		idle:        cfg.Idle,
		family:      cfg.Family,
		unixPath:    cfg.UnixPath,
		proxy:       cfg.Proxy,
		sec:         cfg.Security,
	}
}

// TestConnection dials and immediately closes.
func (c *Client) TestConnection() error {
	addr := net.JoinHostPort(c.host, strconv.Itoa(c.port))
	conn, err := net.DialTimeout("tcp", addr, time.Duration(c.timeout)*time.Second)
	if err != nil {
		return err
	}
	conn.Close()
	return nil
}

// Connect establishes the connection and blocks until closed or Ctrl+C. The
// error (already printed) says why no session was set up; it is nil once a
// session has started, however that session ends.
func (c *Client) Connect() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	proto := "tcp"
	if c.udp {
		proto = "udp"
	}

	addr := net.JoinHostPort(c.host, strconv.Itoa(c.port))
	network, via := proto+c.family, ""
	direct := &net.Dialer{Timeout: time.Duration(c.timeout) * time.Second}
	var dialer contextDialer = direct
	switch {
	case c.unixPath != "":
		proto, network, addr = "unix", "unix", c.unixPath
	case c.proxy.Addr != "":
		dialer, via = &proxyDialer{proxy: c.proxy, d: direct}, "  via "+c.proxy.Addr
	}
	conn, err := dialWithRetry(ctx, dialer, network, addr, c.retries, func(attempt int, wait time.Duration, err error) {
		status(cliInfo.Render(fmt.Sprintf("↻  %s: %v — retry %d/%d in %s", addr, err, attempt, c.retries, wait)))
	})
	if err != nil {
		status(cliErr.Render(fmt.Sprintf("✗  %s: %v", addr, err)))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	defer conn.Close()

	if c.keepAlive {
		if tcp, ok := conn.(*net.TCPConn); ok {
			tcp.SetKeepAlive(true)
			tcp.SetKeepAlivePeriod(30 * time.Second)
		}
	}
	setNoDelay(conn)

	if c.sec.TLS || c.sec.PSK != "" {
		secured, err := c.sec.clientHandshake(conn, func(fp string) {
			status(cliInfo.Render("⚠  server certificate not pinned (SHA-256 " + fp + "); use --pin to prevent MITM"))
		})
		if err != nil {
			status(cliErr.Render(fmt.Sprintf("✗  %s: %v", addr, err)))
			return err
		}
		conn = secured
	}

	status(clientStyle.Render(fmt.Sprintf("✔  Connected to %s://%s%s", proto, addr, via)))

	go func() { <-ctx.Done(); conn.Close() }()

	switch {
	case c.remoteShell:
		remoteShellClient(ctx, conn)
	case c.streaming:
		c.receiveStream(ctx, conn)
	case c.execMode:
		c.execREPL(ctx, conn)
	case c.sendFile != "":
		c.uploadFile(conn)
	case c.recvFile:
		c.downloadFile(conn)
	default:
		relayStdio(ctx, conn, c.shutdownNow, time.Duration(c.timeout)*time.Second, c.idle)
	}
	return nil
}

// ── exec REPL ─────────────────────────────────────────────────────────────────

// execREPL is the interactive command execution client.
//
// The prompt shows the remote working directory. Ctrl+C sends MsgCmdInterrupt
// to kill the running command without closing the session. cd is handled
// server-side and the new cwd is returned via MsgCwd after every command.
//
// Client-side built-ins:
//
//	!upload <local>    upload a file to the server
//	!download <remote> request a file from the server
//	!help              show this list
//	!exit / exit       close the session
func (c *Client) execREPL(ctx context.Context, conn net.Conn) {
	// Wait for MsgCmdReady.
	msgType, payload, err := protocol.ReadPacket(conn)
	if err != nil || msgType != protocol.MsgCmdReady {
		fmt.Println(cliErr.Render("Server did not send ready signal."))
		return
	}
	fmt.Print(cliInfo.Render(string(payload)))

	// Read initial working directory sent right after MsgCmdReady.
	cwd := ""
	if typ2, p2, err2 := protocol.ReadPacket(conn); err2 == nil && typ2 == protocol.MsgCwd {
		cwd = string(p2)
	}

	// --upload FILE: send it now, then carry on into the REPL.
	if c.sendFile != "" {
		c.execUpload(conn, c.sendFile)
	}

	printHelp := func() {
		fmt.Println(cliInfo.Render(`
  Built-in client commands:
    !upload <path>   — upload a local file to the server
    !download <name> — download a file from the server
    !help            — show this message
    !exit            — end the session
  Up/Down            — command history     Tab — complete !commands and local paths
  Ctrl+C             — interrupt the running command (does not close session)
  Any other input is sent to the server as a shell command.
`))
	}

	input := newLineReader()
	for {
		prompt := shortPath(cwd) + " $ "

		line, err := input.ReadLine(cliPrompt.Render(prompt))
		if err != nil {
			fmt.Println()
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			continue
		}

		// Client-side built-ins.
		if strings.HasPrefix(line, "!") || line == "exit" || line == "quit" {
			parts := strings.Fields(line)
			switch parts[0] {
			case "!exit", "!quit", "exit", "quit":
				fmt.Println(cliInfo.Render("Session closed."))
				return
			case "!help":
				printHelp()
				continue
			case "!upload":
				if len(parts) < 2 {
					fmt.Println(cliErr.Render("Usage: !upload <local-path>"))
					continue
				}
				c.execUpload(conn, parts[1])
				continue
			case "!download":
				if len(parts) < 2 {
					fmt.Println(cliErr.Render("Usage: !download <remote-file>"))
					continue
				}
				c.execDownload(conn, parts[1])
				continue
			default:
				fmt.Println(cliErr.Render(fmt.Sprintf("Unknown built-in: %s  (type !help for list)", parts[0])))
				continue
			}
		}

		if err := protocol.SendPacket(conn, protocol.MsgCmdRun, []byte(line)); err != nil {
			fmt.Println(cliErr.Render(fmt.Sprintf("send: %v", err)))
			return
		}

		exitCode := c.collectWithInterrupt(ctx, conn, &cwd)
		if exitCode == 130 {
			fmt.Println(cliExit.Render("^C"))
		} else if exitCode != 0 {
			fmt.Println(cliExit.Render(fmt.Sprintf("[exit %d]", exitCode)))
		}

		select {
		case <-ctx.Done():
			return
		default:
		}
	}
}

// collectWithInterrupt reads output frames until MsgCmdExit.
// Ctrl+C (SIGINT) sends MsgCmdInterrupt to the server rather than killing
// the client. cwdOut is updated whenever a MsgCwd frame arrives.
func (c *Client) collectWithInterrupt(ctx context.Context, conn net.Conn, cwdOut *string) int {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	done := make(chan struct{})
	defer close(done)
	defer signal.Stop(sigCh)

	go func() {
		select {
		case <-sigCh:
			protocol.SendPacket(conn, protocol.MsgCmdInterrupt, nil) //nolint:errcheck
		case <-done:
		case <-ctx.Done():
		}
	}()

	for {
		msgType, payload, err := protocol.ReadPacket(conn)
		if err != nil {
			return -1
		}
		switch msgType {
		case protocol.MsgData:
			os.Stdout.Write(payload) //nolint:errcheck
		case protocol.MsgCmdExit:
			return protocol.DecodeExitCode(payload)
		case protocol.MsgCwd:
			if cwdOut != nil {
				*cwdOut = string(payload)
			}
		case protocol.MsgFileHeader:
			fmt.Println(cliInfo.Render("← receiving file…"))
			name, size, err := protocol.DecodeFileHeader(payload)
			if err != nil {
				fmt.Println(cliErr.Render(fmt.Sprintf("file header: %v", err)))
				return -1
			}
			c.receiveFileInline(conn, name, size)
		}
	}
}

// collectOutput is the simple variant used by file download flows (no interrupt, no cwd).
func (c *Client) collectOutput(conn net.Conn) int {
	return c.collectWithInterrupt(context.Background(), conn, nil)
}

// execUpload sends a file to the server during a REPL session.
// It sends a special MsgCmdRun marker first so the server's exec loop
// knows to expect file transfer frames next.
func (c *Client) execUpload(conn net.Conn, localPath string) {
	info, err := os.Stat(localPath)
	if err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("stat: %v", err)))
		return
	}
	fmt.Println(cliInfo.Render(fmt.Sprintf("Uploading %s (%d bytes)…", info.Name(), info.Size())))

	if err := sendFile(conn, localPath); err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("upload: %v", err)))
		return
	}

	// Wait for server ack.
	msgType, _, err := protocol.ReadPacket(conn)
	if err != nil || msgType != protocol.MsgFileAck {
		fmt.Println(cliErr.Render("no ack from server"))
		return
	}
	fmt.Println(clientStyle.Render(fmt.Sprintf("✔  Uploaded %s", info.Name())))
}

// execDownload asks the server to send a named file.
func (c *Client) execDownload(conn net.Conn, remoteName string) {
	// Tell the server we want a file by sending a special command.
	cmd := "__ncCmdExe_sendfile__ " + remoteName
	if err := protocol.SendPacket(conn, protocol.MsgCmdRun, []byte(cmd)); err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("send: %v", err)))
		return
	}
	// Collect response — may be MsgData (error text) then MsgCmdExit,
	// or a file transfer sequence.
	c.collectOutput(conn)
}

// receiveFileInline saves a file transfer that arrives mid-REPL.
func (c *Client) receiveFileInline(conn net.Conn, name string, size uint64) {
	dest, err := incomingPath(".", name, size)
	if err != nil {
		drainFile(conn)
		fmt.Println(cliErr.Render(fmt.Sprintf("rejected file name %q: %v", name, err)))
		return
	}
	out, err := os.Create(dest)
	if err != nil {
		drainFile(conn)
		fmt.Println(cliErr.Render(fmt.Sprintf("create %s: %v", dest, err)))
		return
	}
	defer out.Close()

	prog := newProgress("receiving", size)
	received, err := receiveFileBody(&connSource{conn}, prog.writer(out), size)
	if err != nil {
		prog.abort()
		out.Close()
		os.Remove(dest)
		fmt.Println(cliErr.Render(fmt.Sprintf("recv: %v", err)))
		return
	}
	prog.finish()
	protocol.SendPacket(conn, protocol.MsgFileAck, nil) //nolint:errcheck
	fmt.Println(clientStyle.Render(fmt.Sprintf("✔  Saved %s (%d bytes, checksum verified)", dest, received)))
}

// ── file transfer helpers (non-exec mode) ────────────────────────────────────

func (c *Client) uploadFile(conn net.Conn) {
	info, err := os.Stat(c.sendFile)
	if err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("stat: %v", err)))
		return
	}
	fmt.Println(cliInfo.Render(fmt.Sprintf("Uploading %s (%d bytes)…", info.Name(), info.Size())))
	if err := sendFile(conn, c.sendFile); err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("upload failed: %v", err)))
		return
	}
	// Wait for ack.
	msgType, _, err := protocol.ReadPacket(conn)
	if err == nil && msgType == protocol.MsgFileAck {
		fmt.Println(clientStyle.Render("✔  Upload complete"))
	}
}

func (c *Client) downloadFile(conn net.Conn) {
	dest, err := recvFile(conn, ".")
	if err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("download failed: %v", err)))
		return
	}
	fmt.Println(clientStyle.Render(fmt.Sprintf("✔  Saved to %s", dest)))
}

// ── screen stream receiver ────────────────────────────────────────────────────

type atomicFrame struct{ p atomic.Pointer[[]byte] }

func (af *atomicFrame) store(b []byte) { af.p.Store(&b) }
func (af *atomicFrame) load() []byte {
	if p := af.p.Load(); p != nil {
		return *p
	}
	return nil
}

type subscriber chan struct{}

type broadcaster struct{ subs atomic.Pointer[[]subscriber] }

func newBroadcaster() *broadcaster {
	b := &broadcaster{}
	empty := []subscriber{}
	b.subs.Store(&empty)
	return b
}

func (b *broadcaster) subscribe() subscriber {
	ch := make(subscriber, 1)
	for {
		old := b.subs.Load()
		next := make([]subscriber, len(*old)+1)
		copy(next, *old)
		next[len(*old)] = ch
		if b.subs.CompareAndSwap(old, &next) {
			return ch
		}
	}
}

func (b *broadcaster) unsubscribe(ch subscriber) {
	for {
		old := b.subs.Load()
		next := make([]subscriber, 0, len(*old))
		for _, s := range *old {
			if s != ch {
				next = append(next, s)
			}
		}
		if b.subs.CompareAndSwap(old, &next) {
			return
		}
	}
}

func (b *broadcaster) notify() {
	for _, s := range *b.subs.Load() {
		select {
		case s <- struct{}{}:
		default:
		}
	}
}

// localHostOnly serves requests whose Host is localhost or a loopback address.
// A web page on another origin that rebinds its DNS name to 127.0.0.1 still
// sends its own name in Host, so it is refused.
func localHostOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Host
		if hh, _, err := net.SplitHostPort(h); err == nil {
			h = hh
		}
		h = strings.Trim(h, "[]")
		if h != "localhost" && h != "127.0.0.1" && h != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

const (
	mjpegBoundary = "mjpegframe"
	viewerPort    = 7070
)

func (c *Client) receiveStream(ctx context.Context, conn net.Conn) {
	frame := &atomicFrame{}
	bc := newBroadcaster()
	viewerAddr := fmt.Sprintf("http://localhost:%d", viewerPort)
	done := make(chan struct{})

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, viewerHTML, c.host, c.host)
	})
	mux.HandleFunc("/stream", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", fmt.Sprintf("multipart/x-mixed-replace; boundary=%s", mjpegBoundary))
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")

		sub := bc.subscribe()
		defer bc.unsubscribe(sub)
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case <-done:
				return
			case <-sub:
			}
			f := frame.load()
			if f == nil {
				continue
			}
			fmt.Fprintf(w, "--%s\r\nContent-Type: image/jpeg\r\nContent-Length: %d\r\n\r\n",
				mjpegBoundary, len(f))
			if _, err := w.Write(f); err != nil {
				return
			}
			fmt.Fprintf(w, "\r\n")
			flusher.Flush()
		}
	})
	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		f := frame.load()
		size := 0
		if f != nil {
			size = len(f)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"connected":true,"frame_bytes":%d}`, size)
	})

	// The viewer shows the remote screen, so it listens on loopback only and
	// rejects other Host headers (DNS rebinding).
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", viewerPort))
	if err != nil {
		fmt.Println(cliErr.Render(fmt.Sprintf("viewer: cannot listen on 127.0.0.1:%d: %v", viewerPort, err)))
		return
	}
	srv := &http.Server{
		Handler:     localHostOnly(mux),
		ReadTimeout: 5 * time.Second,
		IdleTimeout: 30 * time.Second,
	}
	go func() {
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Println(cliErr.Render(fmt.Sprintf("viewer: %v", err)))
		}
	}()
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		srv.Shutdown(shutCtx) //nolint:errcheck
	}()

	fmt.Println(clientStyle.Render("✔  Stream receiver ready"))
	fmt.Println(cliInfo.Render(fmt.Sprintf("   Viewer → %s", viewerAddr)))
	fmt.Println(cliInfo.Render("   Ctrl+C to stop."))

	time.Sleep(150 * time.Millisecond)
	openBrowser(viewerAddr)

	for {
		msgType, payload, err := protocol.ReadPacket(conn)
		if err != nil {
			fmt.Println(cliInfo.Render("Stream ended."))
			close(done)
			return
		}
		if msgType == protocol.MsgFrame {
			frame.store(payload)
			bc.notify()
		}
	}
}

// ── browser launcher ──────────────────────────────────────────────────────────

func openBrowser(url string) {
	var cmd string
	var args []string
	switch runtime.GOOS {
	case "windows":
		cmd, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	case "darwin":
		cmd, args = "open", []string{url}
	default:
		for _, launcher := range []string{"xdg-open", "gnome-open", "kde-open", "sensible-browser"} {
			if _, err := exec.LookPath(launcher); err == nil {
				cmd, args = launcher, []string{url}
				break
			}
		}
		if cmd == "" {
			fmt.Println(cliInfo.Render(fmt.Sprintf("Open your browser: %s", url)))
			return
		}
	}
	if err := exec.Command(cmd, args...).Start(); err != nil {
		fmt.Println(cliInfo.Render(fmt.Sprintf("Open your browser: %s", url)))
	}
}

// ── viewer HTML ───────────────────────────────────────────────────────────────

const viewerHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>ncCmdExe · %s</title>
<style>
  *{margin:0;padding:0;box-sizing:border-box}
  body{background:#0d0d0d;display:flex;flex-direction:column;
       align-items:center;justify-content:center;min-height:100vh;font-family:monospace;color:#ccc}
  #bar{width:100%%;padding:6px 16px;background:#111;display:flex;
       align-items:center;gap:12px;border-bottom:1px solid #222}
  #bar span{font-size:.8rem}
  #dot{width:8px;height:8px;border-radius:50%%;background:#555}
  #dot.ok{background:#04B575}
  #frame{max-width:100%%;max-height:calc(100vh - 34px);display:block}
</style>
</head>
<body>
<div id="bar">
  <div id="dot"></div>
  <span id="label">connecting…</span>
  <span style="margin-left:auto;color:#555">ncCmdExe · %s</span>
</div>
<img id="frame" alt="stream">
<script>
(function(){
  var img=document.getElementById('frame');
  var dot=document.getElementById('dot');
  var lbl=document.getElementById('label');
  var fps=0,t=Date.now();
  function connect(){
    img.onload=function(){dot.className='ok';fps++;var n=Date.now();if(n-t>=1000){lbl.textContent='live · '+fps+' fps';fps=0;t=n;}};
    img.onerror=function(){dot.className='';lbl.textContent='reconnecting…';setTimeout(connect,1500);};
    img.src='/stream?t='+Date.now();
  }
  connect();
})();
</script>
</body>
</html>`

var _ = unsafe.Pointer(nil)

// maxRetryWait caps the exponential backoff between dial attempts.
const maxRetryWait = 30 * time.Second

// dialWithRetry dials, retrying up to retries more times with a doubling wait
// (1s, 2s, 4s, ... capped at maxRetryWait). It stops early if ctx is cancelled.
// onRetry, if non-nil, is called before each wait.
func dialWithRetry(ctx context.Context, d contextDialer, network, addr string, retries int, onRetry func(attempt int, wait time.Duration, err error)) (net.Conn, error) {
	wait := time.Second
	for attempt := 0; ; attempt++ {
		conn, err := d.DialContext(ctx, network, addr)
		if err == nil {
			return conn, nil
		}
		if attempt >= retries || ctx.Err() != nil {
			return nil, err
		}
		if onRetry != nil {
			onRetry(attempt+1, wait, err)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		if wait *= 2; wait > maxRetryWait {
			wait = maxRetryWait
		}
	}
}
