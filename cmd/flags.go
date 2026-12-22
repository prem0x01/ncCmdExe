package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/prem0x01/ncCmdExe/internal/core"
	"github.com/prem0x01/ncCmdExe/internal/scanner"
	"github.com/prem0x01/ncCmdExe/internal/stream"
	"github.com/prem0x01/ncCmdExe/internal/ui"
	"github.com/prem0x01/ncCmdExe/pkg/utils"
	"github.com/spf13/cobra"
)

// ── flags ─────────────────────────────────────────────────────────────────────

var (
	listen    bool
	port      int
	host      string
	udp       bool
	execute   string
	shell     bool
	scan      bool
	scanPorts string
	scanRange string
	version   bool // service version detection (--version-scan)
	jsonOut   bool
	zeroIO    bool
	forwardSp string // -L [bind:]port:host:port

	// Set in RunE: whether -p / --ports were given (not just defaulted).
	portSetExplicitly, portsSetExplicitly bool
	workers                               int
	verbose                               bool
	timeout                               int
	keepAlive                             bool
	shutdownNow                           bool // -N
	keepOpen                              bool // plain listener: keep accepting (--keep-open)
	onceFlag                              bool // server: exit after the first connection (--once)
	maxConns                              int
	retries                               int
	maxFileStr                            string
	streaming                             bool
	execMode                              bool   // framed exec REPL  (server: --exec-mode  client: --exec-mode)
	ttyMode                               bool   // full PTY remote shell (server: serve PTY  client: attach with raw terminal)
	uploadFile                            string // client: upload this file after connecting
	recvFile                              bool   // client: receive a file from server

	idleSecs   int  // -w
	ipv4, ipv6 bool // -4, -6
	unixSock   bool // -U
	proxyAddr  string
	proxyProto string

	bindAddr string
	useTLS   bool
	certFile string
	keyFile  string
	pskFlag  string
	pinFlag  string

	captureDisplay int    // server: --stream — which display index to capture
	captureRegion  string // server: --stream — absolute region "X,Y,WxH", overrides --display
	rememberScreen bool   // server: --stream — approve once on Wayland
	streamFallback bool   // server: --stream — allow noisy per-frame screenshots on Wayland
	captureFPS     int    // server: --stream — frame-rate cap
	captureQuality int    // server: --stream — JPEG quality 1-100
	captureScale   int    // server: --stream — percent of native resolution, 0 = no scaling
)

// streamRate validates --fps and --quality.
func streamRate(fps, quality int) error {
	if fps < 1 || fps > stream.MaxFPS {
		return fmt.Errorf("--fps must be between 1 and %d, got %d", stream.MaxFPS, fps)
	}
	if quality < 1 || quality > 100 {
		return fmt.Errorf("--quality must be between 1 and 100, got %d", quality)
	}
	return nil
}

// ── root command ──────────────────────────────────────────────────────────────

// buildVersion is the release version; set with -ldflags "-X github.com/prem0x01/ncCmdExe/cmd.buildVersion=v1.2.3".
var buildVersion = "dev"

var rootCmd = &cobra.Command{
	Use: "ncCmdExe [host] [port]",
	// Main prints errors, once.
	SilenceErrors: true,
	Version:       buildVersion,
	Short:         "Netcat-style toolkit written in Go",
	Long: `
                      /$$$$$$                      /$$ /$$$$$$$$
                     /$$__  $$                    | $$| $$_____/
 /$$$$$$$   /$$$$$$$| $$  \__/ /$$$$$$/$$$$   /$$$$$$$| $$       /$$   /$$  /$$$$$$
| $$__  $$ /$$_____/| $$      | $$_  $$_  $$ /$$__  $$| $$$$$   |  $$ /$$/ /$$__  $$
| $$  \ $$| $$      | $$      | $$ \ $$ \ $$| $$  | $$| $$__/    \  $$$$/ | $$$$$$$$
| $$  | $$| $$      | $$    $$| $$ | $$ | $$| $$  | $$| $$        >$$  $$ | $$_____/
| $$  | $$|  $$$$$$$|  $$$$$$/| $$ | $$ | $$|  $$$$$$$| $$$$$$$$ /$$/\  $$|  $$$$$$$
|__/  |__/ \_______/ \______/ |__/ |__/ |__/ \_______/|________/|__/  \__/ \_______/

  Developed by: prem0x01

  ── Modes ────────────────────────────────────────────────────────────────────

  (no flags)                  Open the guided interface
  -l [port]                   Listen — plain relay, one connection (like nc)
  -l [port] --keep-open       Listen — plain relay, keep accepting connections
  -l -s                       Listen — PTY bind shell (arrow keys, tab, etc.)
  -l -e "cmd"                 Listen — run fixed command on connect (classic -e)
  -l --exec-mode              Listen — interactive exec REPL with file transfer
  -l --stream                 Listen — stream screen to connecting client
  -l --stream --display 1     Listen — stream a specific monitor
  -l --stream --region X,Y,WxH   Listen — stream only a screen region
  -l --stream --scale 50      Listen — downscale streamed frames to 50%
  <host> <port>               Connect — relay mode (like nc)
  <host> --exec-mode          Connect — interactive exec REPL
  <host> --exec-mode --upload <file>   Upload a file then drop to REPL
  <host> --exec-mode --recv   Receive a file from server
  <host> --stream             Connect — view screen stream in browser
  -S <host>                   Scan ports

  ── Examples ─────────────────────────────────────────────────────────────────

  ncCmdExe                                  # guided interface
  ncCmdExe -l 4444 > file                  # receive a file
  ncCmdExe 10.0.0.5 4444 < file            # send a file
  ncCmdExe -l -p 4444 -s                   # PTY bind shell
  ncCmdExe -l -p 4444 --exec-mode          # exec REPL server
  ncCmdExe 10.0.0.5 -p 4444 --exec-mode    # exec REPL client (interactive)
  ncCmdExe 10.0.0.5 -p 4444 --exec-mode --upload secret.txt
  ncCmdExe -l -p 4444 --stream             # stream screen
  ncCmdExe 10.0.0.5 -p 4444 --stream       # watch stream
  ncCmdExe -S 192.168.1.1 --ports 1-1024   # port scan
`,

	RunE: func(cmd *cobra.Command, args []string) error {
		// Flags parsed fine: from here on errors are runtime errors, not
		// usage mistakes, so don't dump the help text on them.
		cmd.SilenceUsage = true
		portSetExplicitly = cmd.Flags().Changed("port")
		portsSetExplicitly = cmd.Flags().Changed("ports")
		if cmd.Flags().Changed("wait") {
			if idleSecs < 1 {
				return fmt.Errorf("--wait must be at least 1 second")
			}
			if !cmd.Flags().Changed("timeout") {
				timeout = idleSecs
			}
		}
		args, err := netcatArgs(args)
		if err != nil {
			return err
		}
		noAction := computeNoAction()

		if noAction && len(args) == 0 {
			return runTUI("")
		}
		// "HOST -p PORT" is a complete instruction (classic netcat), so only a
		// lone HOST, HOST:PORT or invite code opens the guided flow.
		if noAction && len(args) == 1 && !portSetExplicitly {
			return runTUI(args[0])
		}
		return handleActions(args)
	},
}

// computeNoAction reports whether none of the mode flags were set, meaning
// the CLI should fall back to the interactive TUI menu instead of running
// a direct action. Every flag that selects a mode must be listed here —
// forgetting one (as happened with --tty) causes that mode's flag to be
// silently ignored in favor of the TUI.
func computeNoAction() bool {
	return !listen && !scan && execute == "" && !shell && !streaming && !execMode && !ttyMode &&
		uploadFile == "" && !recvFile &&
		!useTLS && pskFlag == "" && pinFlag == "" && certFile == "" && retries == 0 && !zeroIO && forwardSp == "" &&
		idleSecs == 0 && !ipv4 && !ipv6 && !unixSock && proxyAddr == ""
}

// resolveTarget picks the connection target: the positional arg takes
// priority over the --host flag.
func resolveTarget(host string, args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return host
}

// maxRegionCoord bounds --region's X/Y origin. Combined with
// stream.MaxRegionDim capping width/height, this keeps x+w and y+h in
// parseRegion far from any risk of int overflow, regardless of platform
// int size.
const maxRegionCoord = 1 << 20

// parseRegion parses the --region flag, format "X,Y,WxH" in absolute
// virtual-screen pixel coordinates (the same coordinate space
// screenshot.GetDisplayBounds uses, so a monitor other than the primary
// can have a negative X/Y origin).
func parseRegion(s string) (image.Rectangle, error) {
	parts := strings.Split(s, ",")
	if len(parts) != 3 {
		return image.Rectangle{}, fmt.Errorf("invalid region %q — expected format X,Y,WxH (e.g. 0,0,1280x720)", s)
	}
	x, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil {
		return image.Rectangle{}, fmt.Errorf("invalid region X %q: %w", parts[0], err)
	}
	y, err := strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil {
		return image.Rectangle{}, fmt.Errorf("invalid region Y %q: %w", parts[1], err)
	}
	if x < -maxRegionCoord || x > maxRegionCoord || y < -maxRegionCoord || y > maxRegionCoord {
		return image.Rectangle{}, fmt.Errorf("region origin %d,%d out of supported range (±%d)", x, y, maxRegionCoord)
	}
	dims := strings.SplitN(strings.TrimSpace(parts[2]), "x", 2)
	if len(dims) != 2 {
		return image.Rectangle{}, fmt.Errorf("invalid region size %q — expected WxH (e.g. 1280x720)", parts[2])
	}
	w, err := strconv.Atoi(strings.TrimSpace(dims[0]))
	if err != nil {
		return image.Rectangle{}, fmt.Errorf("invalid region width %q: %w", dims[0], err)
	}
	h, err := strconv.Atoi(strings.TrimSpace(dims[1]))
	if err != nil {
		return image.Rectangle{}, fmt.Errorf("invalid region height %q: %w", dims[1], err)
	}
	if w <= 0 || h <= 0 {
		return image.Rectangle{}, fmt.Errorf("region width/height must be positive, got %dx%d", w, h)
	}
	if w > stream.MaxRegionDim || h > stream.MaxRegionDim {
		return image.Rectangle{}, fmt.Errorf("region %dx%d exceeds maximum supported dimension of %dpx", w, h, stream.MaxRegionDim)
	}
	return image.Rect(x, y, x+w, y+h), nil
}

// resolveCaptureOptions builds stream.CaptureOptions from the --display,
// --region and --scale flags for --stream.
func resolveCaptureOptions(display int, region string, scale int) (stream.CaptureOptions, error) {
	opts := stream.CaptureOptions{Display: display, Scale: scale}
	if region == "" {
		return opts, nil
	}
	rect, err := parseRegion(region)
	if err != nil {
		return opts, err
	}
	opts.Region = &rect
	return opts, nil
}

// prepareStreamOptions validates the --display/--region/--scale flags and
// builds the CaptureOptions for --stream, all before the server starts
// listening — a bad --display value used to only surface once a client
// connected, degrading into a silent, never-resolving retry loop instead
// of a clean startup error. activeDisplays is injected (rather than calling
// utils.ActiveDisplayCount() directly) so this is testable without a real
// display.
func prepareStreamOptions(display int, region string, scale int, activeDisplays int) (stream.CaptureOptions, error) {
	if scale < 0 || scale > 100 {
		return stream.CaptureOptions{}, fmt.Errorf("--scale must be between 1 and 100 (or 0 to disable), got %d", scale)
	}
	opts, err := resolveCaptureOptions(display, region, scale)
	if err != nil {
		return opts, err
	}
	if opts.Region == nil {
		if err := utils.ValidateDisplay(display, activeDisplays, false); err != nil {
			return opts, err
		}
	}
	return opts, nil
}

func init() {
	f := rootCmd.Flags()

	// Connection
	f.BoolVarP(&listen, "listen", "l", false, "Listen for incoming connections")
	f.IntVarP(&port, "port", "p", 4444, "Port number")
	f.StringVarP(&host, "host", "H", "", "Host address (alternative to positional arg)")
	f.BoolVarP(&udp, "udp", "u", false, "Use UDP instead of TCP")
	f.BoolVarP(&ipv4, "ipv4", "4", false, "Use IPv4 only")
	f.BoolVarP(&ipv6, "ipv6", "6", false, "Use IPv6 only")
	f.BoolVarP(&unixSock, "unix", "U", false, "Use a Unix socket: give its path instead of a host and port")
	f.StringVarP(&proxyAddr, "proxy", "x", "", "Connect through this proxy: address[:port]")
	f.StringVarP(&proxyProto, "proxy-type", "X", core.ProxySOCKS5, "Kind of --proxy: 5 (SOCKS5) or connect (HTTP)")
	f.IntVarP(&idleSecs, "wait", "w", 0, "Plain relay: end the session after this many seconds without traffic; also the connection timeout unless -t is given (nc -w)")
	f.IntVarP(&timeout, "timeout", "t", 5, "Connection / scan timeout in seconds")
	f.BoolVarP(&keepAlive, "keep-alive", "k", false, "Enable TCP keep-alive")
	f.IntVar(&retries, "retry", 0, "Client: retry a failed connect this many times with exponential backoff")
	f.IntVar(&maxConns, "max-conns", 0, "Server: maximum simultaneous connections (0 = unlimited)")
	f.StringVar(&maxFileStr, "max-file-size", "1G", "Largest file accepted from a peer, e.g. 500M, 2G (0 = unlimited)")
	f.BoolVarP(&shutdownNow, "shutdown", "N", false, "Plain relay: tell the other side at once when input ends, instead of after it has been quiet for 2 seconds (nc -N)")
	f.BoolVar(&keepOpen, "keep-open", false, "Plain listener: keep accepting connections instead of exiting after the first (nc -k)")
	f.BoolVar(&onceFlag, "once", false, "Server (TCP): exit after the first peer that passes --tls/--psk; rejected peers do not count")

	// Transport security
	f.StringVar(&bindAddr, "bind", "", "Listen address (default: all interfaces; 127.0.0.1 for -e/-s/--exec-mode/--tty)")
	f.BoolVar(&useTLS, "tls", false, "Encrypt with TLS (server: self-signed cert unless --cert/--key; TCP only)")
	f.StringVar(&certFile, "cert", "", "Server TLS certificate (PEM)")
	f.StringVar(&keyFile, "key", "", "Server TLS private key (PEM)")
	f.StringVar(&pskFlag, "psk", "", "Shared secret both sides must know (or set NCCMDEXE_PSK)")
	f.StringVar(&pinFlag, "pin", "", "Client: expected server certificate SHA-256 fingerprint")

	// Execution modes
	f.StringVarP(&execute, "execute", "e", "", "Execute a fixed command on connect (classic nc -e)")
	f.BoolVarP(&shell, "shell", "s", false, "Spawn PTY interactive shell on connect")
	f.BoolVar(&execMode, "exec-mode", false, "Framed exec REPL with file transfer support")

	// File transfer
	f.StringVar(&uploadFile, "upload", "", "Upload this local file after connecting (requires --exec-mode)")
	f.BoolVar(&recvFile, "recv", false, "Receive a file from the server (requires --exec-mode)")

	// Screen streaming
	f.BoolVar(&streaming, "stream", false, "Stream screen (server) / view stream (client)")
	f.IntVar(&captureDisplay, "display", 0, "Display index to capture for --stream (0-based; ignored if --region is set)")
	f.StringVar(&captureRegion, "region", "", "Capture only this absolute region for --stream: X,Y,WxH (e.g. 0,0,1280x720)")
	f.BoolVar(&rememberScreen, "remember-screen", false, "Wayland: approve screen sharing once instead of every time; needs --psk")
	f.BoolVar(&streamFallback, "stream-fallback", false, "Wayland: if silent screen capture is unavailable, take per-frame screenshots (plays the shutter sound and flashes)")
	f.IntVar(&captureFPS, "fps", stream.DefaultFPS, "Most frames per second to send for --stream (1-60)")
	f.IntVar(&captureQuality, "quality", stream.DefaultQuality, "JPEG quality for --stream (1-100); lower uses less bandwidth")
	f.IntVar(&captureScale, "scale", 0, "Downscale streamed frames to this percent of native resolution (1-100); 0 disables scaling")

	// Remote shell
	f.BoolVar(&ttyMode, "tty", false, "Remote shell: serve PTY (-l) or attach with raw terminal (client)")

	// Scanning
	f.BoolVarP(&scan, "scan", "S", false, "Scan ports (add -u for UDP)")
	f.StringVar(&scanPorts, "ports", "1-1000", "Ports to scan (e.g. 80,443 or 1-1000); with -u the default is a list of common UDP ports")
	f.StringVar(&scanRange, "range", "", "IP range to scan (e.g. 192.168.1.1-192.168.1.254)")
	f.BoolVarP(&version, "version-scan", "V", false, "Service version detection during scan")
	f.BoolVarP(&zeroIO, "zero-io", "z", false, "Check which ports are open and exit (like nc -z): exit 0 if any are open, 1 if none; uses --ports, or -p if given alone; -u for UDP")
	f.StringVarP(&forwardSp, "forward", "L", "", "Forward local connections to a remote host: [bind:]port:host:port (binds loopback unless --bind or bind: is given)")
	f.BoolVar(&jsonOut, "json", false, "Scan: print results as JSON on stdout")
	f.IntVar(&workers, "workers", 100, "Scan: number of concurrent probes")
	f.BoolVar(&verbose, "verbose", false, "Verbose scan output")
}

// errReported marks a failure whose message is already on screen.
var errReported = errors.New("already reported")

// Main runs the program and returns its exit code.
func Main() int {
	err := rootCmd.Execute()
	if err == nil {
		return 0
	}
	if !errors.Is(err, errReported) {
		fmt.Fprintln(os.Stderr, "Error:", err)
	}
	return 1
}

// netcatArgs accepts nc's positional forms, "HOST PORT", "-l PORT" and
// "-l ADDRESS PORT", and returns the arguments with the port taken out. With
// -z and -S the port may be a list or range.
func netcatArgs(args []string) ([]string, error) {
	if unixSock {
		if len(args) != 1 || portSetExplicitly {
			return nil, fmt.Errorf("--unix needs exactly one argument, the path of the socket")
		}
		return args, nil
	}
	if len(args) > 2 {
		return nil, fmt.Errorf("too many arguments: %s (expected at most HOST PORT)", strings.Join(args, " "))
	}
	if len(args) == 0 || len(args) == 1 && !listen {
		return args, nil
	}
	last, rest := args[len(args)-1], args[:len(args)-1]
	if !listen && (zeroIO || scan) {
		if portsSetExplicitly || portSetExplicitly {
			return nil, fmt.Errorf("the port is given twice: %q and by flag", last)
		}
		scanPorts, portsSetExplicitly = last, true
		return rest, nil
	}
	n, err := strconv.Atoi(last)
	if err != nil || n < 1 || n > 65535 {
		return nil, fmt.Errorf("%q is not a port (1-65535)", last)
	}
	if portSetExplicitly {
		return nil, fmt.Errorf("the port is given twice: %d and -p %d", n, port)
	}
	port, portSetExplicitly = n, true
	if listen && len(rest) == 1 {
		if bindAddr != "" {
			return nil, fmt.Errorf("the listen address is given twice: %q and --bind %q", rest[0], bindAddr)
		}
		bindAddr = rest[0]
		return nil, nil
	}
	return rest, nil
}

// singleSession reports whether a listener should stop after one connection.
// A plain relay does, like nc: its stdin and stdout can only belong to one
// peer. --keep-open, or a limit on simultaneous peers, asks for more.
func singleSession(mode core.Mode) bool {
	return mode == core.ModeRelay && !keepOpen && maxConns == 0
}

// ── TUI launcher ─────────────────────────────────────────────────────────────

// runTUI runs the guided interface, then whatever was chosen in it. If a
// connection cannot be made it reopens on the review screen with the reason,
// so one wrong digit does not mean starting over.
func runTUI(target string) error {
	m := ui.NewModel()
	if target != "" {
		m = m.WithTarget(target)
	}
	modes := map[string]core.Mode{
		ui.KindTerminal: core.ModeTTY,
		ui.KindCommands: core.ModeExecREPL,
		ui.KindScreen:   core.ModeStream,
		ui.KindRaw:      core.ModeRelay,
	}
	for {
		final, err := tea.NewProgram(m, tea.WithAltScreen()).Run()
		if err != nil {
			return fmt.Errorf("interface: %w", err)
		}
		m = final.(ui.Model)
		act := m.Action()
		mode, chosen := modes[act.Kind]
		if !chosen {
			return nil // the user quit
		}
		sec := core.Security{TLS: act.TLS, PSK: act.PSK, Pin: act.Pin}
		if act.Share {
			sec.BindAll = act.Network
			if !act.Network {
				sec.Bind = "127.0.0.1"
			}
			core.NewServer(core.ServerConfig{
				Port: act.Port, Mode: mode, Security: sec, Once: mode == core.ModeRelay,
				OnReady: func(fp string) { fmt.Println(ui.ShareCard(act, fp)) },
			}).Start()
			return nil
		}
		err = core.NewClient(core.ClientConfig{Host: act.Host, Port: act.Port, Timeout: 5, Mode: mode, Security: sec}).Connect()
		if err == nil || errors.Is(err, context.Canceled) {
			return nil
		}
		m = m.Resume(core.ExplainConnect(err))
	}
}

// ── CLI action handler ────────────────────────────────────────────────────────

// securityFromFlags validates and collects the transport-security flags.
func securityFromFlags() (core.Security, error) {
	psk := pskFlag
	if psk == "" {
		psk = os.Getenv("NCCMDEXE_PSK")
	}
	sec := core.Security{Bind: bindAddr, TLS: useTLS || certFile != "", CertFile: certFile, KeyFile: keyFile, PSK: psk, Pin: pinFlag}
	switch {
	case (certFile == "") != (keyFile == ""):
		return sec, fmt.Errorf("--cert and --key must be given together")
	case pinFlag != "" && !sec.TLS:
		return sec, fmt.Errorf("--pin requires --tls")
	case udp && (sec.TLS || sec.PSK != ""):
		return sec, fmt.Errorf("--tls/--psk are TCP only; drop --udp")
	}
	return sec, nil
}

// ipFamily turns -4 and -6 into the suffix Go's network names use.
func ipFamily() (string, error) {
	switch {
	case ipv4 && ipv6:
		return "", fmt.Errorf("-4 and -6 contradict each other")
	case ipv6 && scanRange != "":
		return "", fmt.Errorf("--range takes IPv4 addresses; drop -6")
	case ipv4:
		return "4", nil
	case ipv6:
		return "6", nil
	}
	return "", nil
}

// selectMode turns the mode flags into a single core.Mode and rejects
// combinations that would otherwise silently pick one.
func selectMode() (core.Mode, error) {
	var set []string
	mode := core.ModeRelay
	pick := func(on bool, name string, m core.Mode) {
		if on {
			set = append(set, name)
			mode = m
		}
	}
	pick(execute != "", "--execute", core.ModeExecute)
	pick(shell, "--shell", core.ModeShell)
	pick(execMode, "--exec-mode", core.ModeExecREPL)
	pick(ttyMode, "--tty", core.ModeTTY)
	pick(streaming, "--stream", core.ModeStream)
	if len(set) > 1 {
		return core.ModeRelay, fmt.Errorf("conflicting mode flags: %s (choose one)", strings.Join(set, ", "))
	}
	return mode, nil
}

func handleActions(args []string) error {
	target := resolveTarget(host, args)
	sec, err := securityFromFlags()
	if err != nil {
		return err
	}

	mode, err := selectMode()
	if err != nil {
		return err
	}
	if udp && listen && (mode == core.ModeShell || mode == core.ModeExecREPL || mode == core.ModeTTY || mode == core.ModeStream) {
		return fmt.Errorf("--udp only supports plain relay (print datagrams) and -e (run a command per datagram); %s needs TCP", mode)
	}
	if udp && !listen && mode != core.ModeRelay {
		return fmt.Errorf("--udp client only supports plain relay; %s needs TCP", mode)
	}
	if err := validateTransferFlags(mode, listen); err != nil {
		return err
	}
	limit, err := parseSize(maxFileStr)
	if err != nil {
		return fmt.Errorf("--max-file-size: %w", err)
	}
	core.SetMaxFileSize(limit)
	if retries < 0 {
		return fmt.Errorf("--retry must be >= 0")
	}
	if maxConns < 0 {
		return fmt.Errorf("--max-conns must be >= 0")
	}
	if keepOpen && onceFlag {
		return fmt.Errorf("--keep-open and --once contradict each other")
	}
	if scan && (listen || mode != core.ModeRelay) {
		return fmt.Errorf("--scan cannot be combined with --listen or a mode flag")
	}

	family, err := ipFamily()
	if err != nil {
		return err
	}
	var proxy core.Proxy
	if proxyAddr != "" {
		if listen || scan || zeroIO || udp || unixSock || forwardSp != "" {
			return fmt.Errorf("--proxy is for connecting over TCP; it cannot be combined with --listen, --scan, --zero-io, --udp, --unix or --forward")
		}
		if proxy, err = core.ParseProxy(proxyProto, proxyAddr); err != nil {
			return err
		}
	}
	unixPath := ""
	if unixSock {
		if scan || zeroIO || udp || forwardSp != "" || sec.Bind != "" || family != "" {
			return fmt.Errorf("--unix cannot be combined with --scan, --zero-io, --udp, --forward, --bind, -4 or -6")
		}
		unixPath = target
	}
	if idleSecs > 0 && (mode != core.ModeRelay || scan || forwardSp != "" || uploadFile != "") {
		return fmt.Errorf("--wait only applies to a plain relay (and to -z, as its timeout)")
	}
	idle := time.Duration(idleSecs) * time.Second

	if forwardSp != "" {
		if listen || scan || zeroIO || mode != core.ModeRelay || udp {
			return fmt.Errorf("--forward cannot be combined with --listen, --scan, --zero-io, --udp or a mode flag")
		}
		if useTLS || pskFlag != "" || pinFlag != "" {
			return fmt.Errorf("--forward relays plain TCP; --tls/--psk/--pin are not supported with it")
		}
		return runForward(forwardSp, sec.Bind, family)
	}

	if zeroIO {
		return runZeroIO(target, family, udp, listen, scan, mode)
	}

	switch {
	case listen:
		cfg := core.ServerConfig{Port: port, UDP: udp, KeepAlive: keepAlive, Once: onceFlag || singleSession(mode), MaxConns: maxConns, Mode: mode, Command: execute, Security: sec, ShutdownNow: shutdownNow,
			Idle: idle, Family: family, UnixPath: unixPath}
		if mode == core.ModeStream {
			opts, err := prepareStreamOptions(captureDisplay, captureRegion, captureScale, utils.ActiveDisplayCount())
			if err != nil {
				return err
			}
			if err := streamRate(captureFPS, captureQuality); err != nil {
				return err
			}
			opts.FPS, opts.Quality = captureFPS, captureQuality
			opts.AllowScreenshots = streamFallback
			if opts.Remember = rememberScreen; rememberScreen && sec.PSK == "" {
				return fmt.Errorf("--remember-screen needs --psk: without the approval dialog, anyone who can connect could watch your screen")
			}
			cfg.Capture = opts
		}
		core.NewServer(cfg).Start()

	case scan:
		if workers < 1 {
			return fmt.Errorf("--workers must be >= 1")
		}
		kind := scanner.TCPScan
		if udp {
			if version {
				return fmt.Errorf("--version-scan is TCP only; drop --udp")
			}
			kind = scanner.UDPScan
			if !portsSetExplicitly {
				scanPorts = scanner.CommonUDPPorts
			}
			if target != "" {
				if _, err := net.ResolveIPAddr("ip"+family, target); err != nil {
					return err
				}
			}
		}
		format := ""
		if jsonOut {
			format = "json"
		}
		sc := scanner.New(scanner.ScannerConfig{
			Timeout:      time.Duration(timeout) * time.Second,
			Verbose:      verbose,
			Version:      version,
			MaxWorkers:   workers,
			OutputFormat: format,
			ScanType:     kind,
			// The check for a live host uses TCP, which says nothing about UDP.
			SKipHostDomain: udp,
			Family:         family,
		})
		var out any
		switch {
		case scanRange != "":
			res, err := sc.ScanRange(scanRange, scanPorts)
			if err != nil {
				return fmt.Errorf("scan range: %w", err)
			}
			out = res
		case target != "":
			res, err := sc.ScanHost(target, scanPorts)
			if err != nil {
				return fmt.Errorf("scan host: %w", err)
			}
			out = res
		default:
			return fmt.Errorf("scan requires a target host or --range")
		}
		if jsonOut {
			enc := json.NewEncoder(os.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(out)
		}

	case target != "":
		err := core.NewClient(core.ClientConfig{
			Host: target, Port: port, UDP: udp, Timeout: timeout, KeepAlive: keepAlive, Retries: retries,
			Mode: mode, SendFile: uploadFile, RecvFile: recvFile, Security: sec, ShutdownNow: shutdownNow,
			Idle: idle, Family: family, UnixPath: unixPath, Proxy: proxy,
		}).Connect()
		if err != nil {
			return errReported
		}

	default:
		return fmt.Errorf("nothing to do — run 'ncCmdExe --help'")
	}

	return nil
}

// parseSize parses a byte count with an optional K/M/G/T suffix (powers of
// 1024), e.g. "500M". "0" means no limit.
func parseSize(s string) (uint64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	s = strings.TrimSuffix(s, "B")
	mult := uint64(1)
	if n := len(s); n > 0 {
		switch s[n-1] {
		case 'K':
			mult = 1 << 10
		case 'M':
			mult = 1 << 20
		case 'G':
			mult = 1 << 30
		case 'T':
			mult = 1 << 40
		}
		if mult != 1 {
			s = s[:n-1]
		}
	}
	v, err := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	if v != 0 && v > ^uint64(0)/mult {
		return 0, fmt.Errorf("size too large")
	}
	return v * mult, nil
}

// runForward implements -L: listen locally and relay each connection to the
// target until interrupted.
func runForward(spec, bind, family string) error {
	cfg, err := core.ParseForward(spec, bind)
	if err != nil {
		return err
	}
	cfg.MaxConns = maxConns
	cfg.Family = family
	cfg.DialTimeout = time.Duration(timeout) * time.Second
	cfg.Logf = func(format string, args ...any) {
		if verbose {
			fmt.Fprintf(os.Stderr, format+"\n", args...)
		}
	}
	f, err := core.NewForwarder(cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Forwarding %s -> %s (Ctrl-C to stop)\n", f.Addr(), cfg.Target)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return f.Serve(ctx)
}

// runZeroIO implements -z: probe ports, print the open ones, and exit non-zero
// when none are open so it can be used in scripts.
func runZeroIO(target, family string, udp, listening, scanning bool, mode core.Mode) error {
	if listening || scanning || mode != core.ModeRelay {
		return fmt.Errorf("--zero-io cannot be combined with --listen, --scan or a mode flag")
	}
	if target == "" {
		return fmt.Errorf("--zero-io needs a target host")
	}
	if workers < 1 {
		return fmt.Errorf("--workers must be >= 1")
	}
	ports := scanPorts
	if !portsSetExplicitly && portSetExplicitly {
		ports = strconv.Itoa(port)
	}
	kind := scanner.TCPScan
	if udp {
		kind = scanner.UDPScan
		if !portsSetExplicitly && !portSetExplicitly {
			ports = scanner.CommonUDPPorts
		}
	}
	if _, err := net.ResolveIPAddr("ip"+family, target); err != nil {
		return err
	}
	sc := scanner.New(scanner.ScannerConfig{
		Timeout:        time.Duration(timeout) * time.Second,
		MaxWorkers:     workers,
		SKipHostDomain: true,
		ScanType:       kind,
		Family:         family,
	})
	results, err := sc.Check(target, ports)
	if err != nil {
		return err
	}
	open := false
	var silent []string
	for _, r := range results {
		switch {
		case r.Open:
			open = true
			fmt.Printf("%s %d open\n", target, r.Port)
		case r.State == scanner.StateNoReply:
			silent = append(silent, strconv.Itoa(r.Port))
		}
	}
	if len(silent) > 0 {
		fmt.Fprintf(os.Stderr, "%s: no reply on UDP %s (may be open, or blocked by a firewall)\n", target, strings.Join(silent, ","))
	}
	if !open {
		return errReported // the exit code is the answer
	}
	return nil
}

// validateTransferFlags rejects --upload / --recv combinations that cannot work.
// File transfer only exists inside the exec REPL protocol, and only the client
// can start an upload.
func validateTransferFlags(mode core.Mode, listening bool) error {
	if recvFile {
		return fmt.Errorf("--recv is not supported: connect with --exec-mode and use  !download <file>  at the prompt")
	}
	if uploadFile != "" {
		switch {
		case listening:
			return fmt.Errorf("--upload is a client option; remove --listen (the server accepts uploads in --exec-mode)")
		case mode != core.ModeExecREPL:
			return fmt.Errorf("--upload requires --exec-mode")
		}
	}
	return nil
}
