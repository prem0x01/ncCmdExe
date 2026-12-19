package ui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/prem0x01/ncCmdExe/internal/scanner"
)

// ── screens and steps ─────────────────────────────────────────────────────────

type screen int

const (
	menuScreen   screen = iota // pick what to do
	formScreen                 // answer the questions for the chosen mode
	resultScreen               // scan results
	helpScreen
)

// step is one question in the guided form.
type step int

const (
	stepAddr     step = iota // host:port, or just a port
	stepPorts                // ports to scan
	stepPassword             // optional shared password
	stepEncrypt              // TLS yes/no
	stepWho                  // who may connect (risky servers only)
	stepConfirm              // review and start
)

// ── styles ────────────────────────────────────────────────────────────────────
// Adaptive colours: readable on both light and dark terminals.

var (
	colAccent = lipgloss.AdaptiveColor{Light: "#0969DA", Dark: "#58A6FF"}
	colWarn   = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#D29922"}
	colDanger = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#FF7B72"}
	colOK     = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	colDim    = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}

	boldStyle   = lipgloss.NewStyle().Bold(true)
	accentStyle = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	warnStyle   = lipgloss.NewStyle().Foreground(colWarn)
	dangerStyle = lipgloss.NewStyle().Foreground(colDanger).Bold(true)
	okStyle     = lipgloss.NewStyle().Foreground(colOK).Bold(true)
	dimStyle    = lipgloss.NewStyle().Foreground(colDim)
	codeStyle   = lipgloss.NewStyle().Foreground(colAccent)
	keyStyle    = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
)

const bannerASCII = `                      /$$$$$$                      /$$ /$$$$$$$$
                     /$$__  $$                    | $$| $$_____/
 /$$$$$$$   /$$$$$$$| $$  \__/ /$$$$$$/$$$$   /$$$$$$$| $$       /$$   /$$  /$$$$$$
| $$__  $$ /$$_____/| $$      | $$_  $$_  $$ /$$__  $$| $$$$$   |  $$ /$$/ /$$__  $$
| $$  \ $$| $$      | $$      | $$ \ $$ \ $$| $$  | $$| $$__/    \  $$$$/ | $$$$$$$$
| $$  | $$| $$      | $$    $$| $$ | $$ | $$| $$  | $$| $$        >$$  $$ | $$_____/
| $$  | $$|  $$$$$$$|  $$$$$$/| $$ | $$ | $$|  $$$$$$$| $$$$$$$$ /$$/\  $$|  $$$$$$$
|__/  |__/ \_______/ \______/ |__/ |__/ |__/ \_______/|________/|__/  \__/ \_______/`

// ── action returned to the caller ─────────────────────────────────────────────

// Action is returned to the caller after the TUI exits.
type Action struct {
	Kind string
	Host string
	Port int

	PSK     string // shared password, "" = none
	TLS     bool   // encrypt the connection
	Network bool   // server: accept connections from other machines (not only this one)
}

// ── modes ─────────────────────────────────────────────────────────────────────

// mode describes one thing the user can do.
type mode struct {
	key     string // number hotkey
	kind    string // Action.Kind
	group   string
	title   string
	role    string // "join" (connect out), "host" (wait for others) or "tool"
	summary string // one line, shown under the highlighted menu entry
	what    string // longer explanation on the form screen
	warn    string
	how     string // prompt for the first question
	example string
	cliBase string // equivalent command line, without address/security flags
	server  bool   // asks for a port only
	risky   bool   // lets the other side run commands here
	scan    bool
}

var modes = []mode{
	{
		key: "1", kind: "remote-shell-client", group: "Control another computer", role: "join",
		title:   "Connect to a remote terminal",
		summary: "Get a live shell on another machine (arrow keys, tab and vim all work).",
		what:    "You will get a full interactive shell on the other machine. Press Ctrl+] at any time to disconnect. The other machine must already be running \"Share this machine's terminal\".",
		how:     "Address of the machine to connect to",
		example: "10.0.0.5:4444",
		cliBase: "--tty",
	},
	{
		key: "2", kind: "remote-shell-server", group: "Control another computer", role: "host",
		title:   "Share this machine's terminal",
		summary: "Let someone open a shell on THIS machine.",
		what:    "This machine waits on a port. Whoever connects with \"Connect to a remote terminal\" gets a full shell here.",
		warn:    "Whoever connects can do anything your user account can. Set a password.",
		how:     "Port to wait on",
		example: "4444",
		cliBase: "-l --tty", server: true, risky: true,
	},
	{
		key: "3", kind: "exec-client", group: "Run commands and move files", role: "join",
		title:   "Send commands to a remote machine",
		summary: "Type a command, get its output back. Upload and download files.",
		what:    "Connects to a machine running the command server. Type one command at a time. For files use  !upload <file>  or  !download <file>. Type  !exit  to quit.",
		how:     "Address of the command server",
		example: "10.0.0.5:4444",
		cliBase: "--exec-mode",
	},
	{
		key: "4", kind: "exec-server", group: "Run commands and move files", role: "host",
		title:   "Let a remote machine run commands here",
		summary: "Wait for a command client; its commands run on THIS machine.",
		what:    "Waits for a command client. Each command it sends runs here and the output goes back. The client can also upload and download files.",
		warn:    "Whoever connects can run any command as your user and read your files. Set a password.",
		how:     "Port to wait on",
		example: "4444",
		cliBase: "-l --exec-mode", server: true, risky: true,
	},
	{
		key: "5", kind: "stream-recv", group: "Share a screen", role: "join",
		title:   "Watch a remote screen",
		summary: "See another machine's screen live in your browser.",
		what:    "Connects to a machine that is sharing its screen and opens a browser window with the live view.",
		how:     "Address of the machine sharing its screen",
		example: "10.0.0.5:4444",
		cliBase: "--stream",
	},
	{
		key: "6", kind: "stream-send", group: "Share a screen", role: "host",
		title:   "Share my screen",
		summary: "Stream your screen to whoever connects.",
		what:    "Waits for a viewer. Once connected, your screen is streamed live.",
		warn:    "Your whole screen, including notifications and other windows, is visible to the viewer.",
		how:     "Port to wait on",
		example: "4444",
		cliBase: "-l --stream", server: true,
	},
	{
		key: "7", kind: "connect", group: "Raw network connection", role: "join",
		title:   "Connect to a host and port",
		summary: "A plain TCP pipe: what you type is sent, replies are shown.",
		what:    "Opens a plain TCP connection. Everything you type is sent; everything the other side sends is shown. Like classic netcat.",
		how:     "Address to connect to",
		example: "scanme.nmap.org:80",
		cliBase: "",
	},
	{
		key: "8", kind: "listen", group: "Raw network connection", role: "host",
		title:   "Wait for an incoming connection",
		summary: "Open a port and show whatever connects and sends.",
		what:    "Opens a port on this machine and waits. When someone connects, their data appears here and what you type goes back.",
		how:     "Port to wait on",
		example: "4444",
		cliBase: "-l", server: true,
	},
	{
		key: "9", kind: "scan", group: "Tools", role: "tool",
		title:   "Scan a machine for open ports",
		summary: "Find which ports on a machine accept connections.",
		what:    "Tests ports on the target and lists the open ones with the service name. Only scan machines you own or have permission to test.",
		how:     "Hostname or IP address to scan",
		example: "192.168.1.1",
		scan:    true,
	},
}

// stepsFor returns the questions for a mode, in order.
func stepsFor(md mode) []step {
	if md.scan {
		return []step{stepAddr, stepPorts}
	}
	s := []step{stepAddr, stepPassword, stepEncrypt}
	if md.server && md.risky {
		s = append(s, stepWho)
	}
	return append(s, stepConfirm)
}

// ── model ─────────────────────────────────────────────────────────────────────

type Model struct {
	screen  screen
	cursor  int // index into modes
	modeIdx int
	stepIdx int

	spinner   spinner.Model
	textInput textinput.Model

	// answers
	addr     string
	ports    string
	password string
	encrypt  bool
	network  bool

	isLoading bool
	errMsg    string
	scanTitle string
	scanRows  []scanner.ScanResult
	scanErr   string

	width, height int
	action        Action
}

func NewModel() Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colOK)

	ti := textinput.New()
	ti.Prompt = "› "
	ti.PromptStyle = accentStyle
	ti.Focus()

	return Model{screen: menuScreen, spinner: sp, textInput: ti, width: 80, height: 24}
}

func (m Model) Action() Action { return m.action }

// StateToConnect pre-fills the "connect to a host and port" form (used by the CLI).
func (m *Model) StateToConnect(hostPort string) {
	for i, md := range modes {
		if md.kind == "connect" {
			m.modeIdx, m.cursor = i, i
		}
	}
	m.screen, m.stepIdx = formScreen, 0
	m.addr = hostPort
	m.enterStep()
}

func (m Model) mode() mode { return modes[m.modeIdx] }
func (m Model) steps() []step {
	return stepsFor(m.mode())
}
func (m Model) curStep() step { return m.steps()[m.stepIdx] }

// ── tea interface ─────────────────────────────────────────────────────────────

func (m Model) Init() tea.Cmd { return m.spinner.Tick }

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.KeyMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		switch m.screen {
		case menuScreen:
			return m.updateMenu(msg)
		case helpScreen:
			m.screen = menuScreen
			return m, nil
		case resultScreen:
			return m.updateResult(msg)
		default:
			return m.updateForm(msg)
		}

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case scanResultMsg:
		if !m.isLoading {
			return m, nil // the user left the scan screen; drop the late result
		}
		m.isLoading = false
		rows := msg.results
		sort.Slice(rows, func(i, j int) bool { return rows[i].Port < rows[j].Port })
		m.scanRows = rows
		m.screen = resultScreen
		return m, nil
	}
	return m, nil
}

func (m Model) updateMenu(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	switch k {
	case "q", "esc":
		return m, tea.Quit
	case "up", "k":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j":
		if m.cursor < len(modes)-1 {
			m.cursor++
		}
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = len(modes) - 1
	case "?", "h":
		m.screen = helpScreen
	case "enter", " ":
		return m.startMode(m.cursor), nil
	default:
		for i, md := range modes {
			if md.key == k {
				m.cursor = i
				return m.startMode(i), nil
			}
		}
	}
	return m, nil
}

func (m Model) startMode(i int) Model {
	m.modeIdx, m.cursor = i, i
	m.screen, m.stepIdx = formScreen, 0
	m.addr, m.ports, m.password = "", "", ""
	m.encrypt, m.network = false, false
	m.errMsg = ""
	m.enterStep()
	return m
}

func (m Model) updateResult(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "r":
		// scan again: back to the first question with the old answers kept
		m.screen, m.stepIdx = formScreen, 0
		m.enterStep()
	case "esc", "q":
		m.screen = menuScreen
	}
	return m, nil
}

// enterStep prepares the text input for the current step.
func (m *Model) enterStep() {
	ti := &m.textInput
	ti.EchoMode = textinput.EchoNormal
	ti.SetValue("")
	ti.Placeholder = ""
	md := m.mode()
	switch m.curStep() {
	case stepAddr:
		ti.SetValue(m.addr)
		if md.server {
			ti.Placeholder = md.example
		} else if md.scan {
			ti.Placeholder = md.example
		} else {
			ti.Placeholder = "host:port   e.g. " + md.example
		}
	case stepPorts:
		ti.SetValue(m.ports)
		ti.Placeholder = "1-1000"
	case stepPassword:
		ti.EchoMode = textinput.EchoPassword
		ti.EchoCharacter = '•'
		ti.SetValue(m.password)
		ti.Placeholder = "leave empty for no password"
	case stepEncrypt:
		m.encrypt = m.password != "" || m.encrypt
	}
	ti.CursorEnd()
	ti.Focus()
}

func (m Model) updateForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	st := m.curStep()

	switch k {
	case "esc":
		m.errMsg = ""
		m.isLoading = false
		if m.stepIdx == 0 {
			m.screen = menuScreen
			return m, nil
		}
		m = m.saveInput()
		m.stepIdx--
		m.enterStep()
		return m, nil
	case "enter":
		return m.submit()
	}

	// choice steps take keys instead of text
	switch st {
	case stepEncrypt:
		switch k {
		case "y", "Y", "left", "right", "up", "down", "tab", "n", "N":
			if k == "y" || k == "Y" {
				m.encrypt = true
			} else if k == "n" || k == "N" {
				m.encrypt = false
			} else {
				m.encrypt = !m.encrypt
			}
		}
		return m, nil
	case stepWho:
		switch k {
		case "1":
			m.network = false
		case "2":
			m.network = true
		case "left", "right", "up", "down", "tab":
			m.network = !m.network
		}
		return m, nil
	case stepConfirm:
		return m, nil
	}

	m.errMsg = ""
	var cmd tea.Cmd
	m.textInput, cmd = m.textInput.Update(msg)
	return m, cmd
}

// saveInput stores the text field into the answer for the current step.
func (m Model) saveInput() Model {
	v := strings.TrimSpace(m.textInput.Value())
	switch m.curStep() {
	case stepAddr:
		m.addr = v
	case stepPorts:
		m.ports = v
	case stepPassword:
		m.password = m.textInput.Value() // keep spaces: they may be part of the password
	}
	return m
}

func (m Model) submit() (tea.Model, tea.Cmd) {
	md := m.mode()
	st := m.curStep()
	m = m.saveInput()
	m.errMsg = ""

	switch st {
	case stepAddr:
		if m.addr == "" {
			m.errMsg = "Please enter a value first."
			return m, nil
		}
		if md.scan {
			if strings.ContainsAny(m.addr, " \t") {
				m.errMsg = "A hostname or IP address cannot contain spaces."
				return m, nil
			}
		} else if md.server {
			if _, err := parsePort(m.addr); err != nil {
				m.errMsg = err.Error()
				return m, nil
			}
		} else if _, _, err := parseHostPort(m.addr); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}

	case stepPorts:
		if m.isLoading {
			return m, nil // a scan is already running
		}
		if m.ports == "" {
			m.ports = "1-1000"
		}
		if err := validatePortList(m.ports); err != nil {
			m.errMsg = err.Error()
			return m, nil
		}
		m.isLoading = true
		m.scanTitle = m.addr
		return m, m.doScan(m.addr, m.ports)

	case stepConfirm:
		m.action = m.buildAction()
		return m, tea.Quit
	}

	m.stepIdx++
	m.enterStep()
	return m, nil
}

func (m Model) buildAction() Action {
	md := m.mode()
	a := Action{Kind: md.kind, PSK: m.password, TLS: m.encrypt, Network: m.network}
	if md.server {
		a.Port, _ = parsePort(m.addr)
		// Servers that cannot run commands are reachable from the network by default.
		if !md.risky {
			a.Network = true
		}
	} else {
		a.Host, a.Port, _ = parseHostPort(m.addr)
	}
	return a
}

// doScan runs a port scan asynchronously.
func (m Model) doScan(target, ports string) tea.Cmd {
	return func() tea.Msg {
		sc := scanner.New(scanner.ScannerConfig{
			Timeout:        3 * time.Second,
			Version:        true,
			SKipHostDomain: true,
		})
		return scanResultMsg{results: sc.ScanHostWithResults(target, ports)}
	}
}

type scanResultMsg struct{ results []scanner.ScanResult }

// ── input helpers ─────────────────────────────────────────────────────────────

func parsePort(s string) (int, error) {
	p, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not a valid port number (e.g. 4444)", s)
	}
	if p < 1 || p > 65535 {
		return 0, fmt.Errorf("port must be 1–65535 (got %d)", p)
	}
	return p, nil
}

func parseHostPort(s string) (string, int, error) {
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return "", 0, fmt.Errorf("missing port — use host:port, e.g. example.com:80")
	}
	h := strings.TrimSpace(s[:i])
	if h == "" {
		return "", 0, fmt.Errorf("missing host — use host:port, e.g. example.com:80")
	}
	p, err := parsePort(s[i+1:])
	if err != nil {
		return "", 0, err
	}
	return h, p, nil
}

// validatePortList checks "80", "80,443" and "1-1000" style lists.
func validatePortList(s string) error {
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return fmt.Errorf("empty entry in the port list — use e.g. 22,80,443 or 1-1000")
		}
		lo, hi, isRange := strings.Cut(part, "-")
		a, err := parsePort(lo)
		if err != nil {
			return err
		}
		if isRange {
			b, err := parsePort(hi)
			if err != nil {
				return err
			}
			if b < a {
				return fmt.Errorf("range %q is backwards — put the smaller port first", part)
			}
		}
	}
	return nil
}

// cliEquivalent builds the command line that does the same as the form.
func (m Model) cliEquivalent() string {
	md := m.mode()
	parts := []string{"ncCmdExe"}
	if md.server {
		parts = append(parts, md.cliBase, "-p", m.addr)
	} else if h, p, err := parseHostPort(m.addr); err == nil {
		parts = append(parts, h, "-p", strconv.Itoa(p))
		if md.cliBase != "" {
			parts = append(parts, md.cliBase)
		}
	}
	if m.encrypt {
		parts = append(parts, "--tls")
	}
	if m.password != "" {
		parts = append(parts, "--psk", "<password>")
	}
	if md.server && md.risky && m.network {
		parts = append(parts, "--bind", "0.0.0.0")
	}
	return strings.Join(parts, " ")
}

// ── views ─────────────────────────────────────────────────────────────────────

func (m Model) View() string {
	switch m.screen {
	case helpScreen:
		return m.viewHelp()
	case resultScreen:
		return m.viewResult()
	case formScreen:
		return m.viewForm()
	}
	return m.viewMenu()
}

func (m Model) contentWidth() int {
	w := m.width - 4
	if w > 92 {
		w = 92
	}
	if w < 40 {
		w = 40
	}
	return w
}

func (m Model) wrap(s string) string {
	return lipgloss.NewStyle().Width(m.contentWidth()).Render(s)
}

func (m Model) rule() string {
	return dimStyle.Render(strings.Repeat("─", m.contentWidth()))
}

func hint(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, keyStyle.Render(pairs[i])+" "+dimStyle.Render(pairs[i+1]))
	}
	return strings.Join(out, dimStyle.Render("   ·   "))
}

func (m Model) viewMenu() string {
	var lines []string
	cursorLine := 0

	showBanner := m.height >= 36 && m.width >= 84
	if showBanner {
		for _, l := range strings.Split(bannerASCII, "\n") {
			lines = append(lines, accentStyle.Render(l))
		}
		lines = append(lines, dimStyle.Render("netcat-style remote access toolkit  ·  by prem0x01"), "")
	} else {
		lines = append(lines, accentStyle.Render("ncCmdExe")+dimStyle.Render("  —  netcat-style remote access toolkit"), "")
	}

	lines = append(lines,
		boldStyle.Render("What do you want to do?"),
		dimStyle.Render("“Host” = this machine waits for the other side.  “Join” = this machine connects to a host."),
		"",
	)

	last := ""
	for i, md := range modes {
		if md.group != last {
			if last != "" {
				lines = append(lines, "")
			}
			lines = append(lines, dimStyle.Render(strings.ToUpper(md.group)))
			last = md.group
		}
		tag := ""
		switch md.role {
		case "host":
			tag = warnStyle.Render("host")
		case "join":
			tag = okStyle.Render("join")
		}
		if i == m.cursor {
			cursorLine = len(lines)
			lines = append(lines,
				fmt.Sprintf(" %s %s  %s  %s", accentStyle.Render("▶"), keyStyle.Render(md.key), accentStyle.Render(md.title), tag))
			lines = append(lines, "       "+dimStyle.Render(md.summary))
			if md.warn != "" {
				lines = append(lines, "       "+warnStyle.Render("! "+md.warn))
			}
		} else {
			lines = append(lines, fmt.Sprintf("   %s  %s  %s", dimStyle.Render(md.key), md.title, tag))
		}
	}

	footer := []string{"", m.rule(), hint("↑/↓", "move", "Enter", "select", "1-9", "jump", "?", "help", "q", "quit")}

	// Scroll the list if the terminal is short.
	avail := m.height - len(footer)
	if avail < 3 {
		avail = 3
	}
	if len(lines) > avail {
		start := cursorLine - avail/2
		if start < 0 {
			start = 0
		}
		if start > len(lines)-avail {
			start = len(lines) - avail
		}
		lines = lines[start : start+avail]
	}
	return strings.Join(append(lines, footer...), "\n")
}

func (m Model) viewForm() string {
	md := m.mode()
	st := m.curStep()
	steps := m.steps()
	var b strings.Builder

	// header with progress
	b.WriteString(accentStyle.Render(md.title))
	if md.role != "tool" {
		b.WriteString("  " + dimStyle.Render("("+md.role+")"))
	}
	b.WriteString("\n")
	dots := make([]string, len(steps))
	for i := range steps {
		switch {
		case i < m.stepIdx:
			dots[i] = okStyle.Render("●")
		case i == m.stepIdx:
			dots[i] = accentStyle.Render("●")
		default:
			dots[i] = dimStyle.Render("○")
		}
	}
	fmt.Fprintf(&b, "%s  %s\n", strings.Join(dots, " "), dimStyle.Render(fmt.Sprintf("step %d of %d", m.stepIdx+1, len(steps))))
	b.WriteString(m.rule() + "\n\n")

	if m.stepIdx == 0 {
		b.WriteString(m.wrap(md.what) + "\n\n")
		if md.warn != "" {
			b.WriteString(m.wrap(warnStyle.Render("! "+md.warn)) + "\n\n")
		}
	} else if st != stepConfirm {
		b.WriteString(m.answersSoFar())
	}

	switch st {
	case stepAddr:
		b.WriteString(boldStyle.Render(md.how) + "\n")
		b.WriteString(dimStyle.Render("e.g.  "+md.example) + "\n\n")
		b.WriteString(m.textInput.View() + "\n")

	case stepPorts:
		b.WriteString(boldStyle.Render("Which ports?") + "\n")
		b.WriteString(dimStyle.Render("Press Enter for 1-1000, or type e.g.  22,80,443  or  1-65535") + "\n\n")
		b.WriteString(m.textInput.View() + "\n")
		if m.isLoading {
			fmt.Fprintf(&b, "\n%s Scanning %s … this can take a little while.\n", m.spinner.View(), m.scanTitle)
		}

	case stepPassword:
		if md.server {
			b.WriteString(boldStyle.Render("Require a password? (recommended)") + "\n")
			b.WriteString(m.wrap(dimStyle.Render("Only people who know it can connect. Share it with the other side over a channel you trust. Press Enter to skip.")) + "\n\n")
		} else {
			b.WriteString(boldStyle.Render("Does the other side require a password?") + "\n")
			b.WriteString(m.wrap(dimStyle.Render("Type it here. If it does not, press Enter to skip.")) + "\n\n")
		}
		b.WriteString(m.textInput.View() + "\n")

	case stepEncrypt:
		if md.server {
			b.WriteString(boldStyle.Render("Encrypt the connection?") + "\n")
			b.WriteString(m.wrap(dimStyle.Render("Stops people on the network reading or changing the traffic. The client must also choose encryption.")) + "\n\n")
		} else {
			b.WriteString(boldStyle.Render("Is the other side encrypted?") + "\n")
			b.WriteString(m.wrap(dimStyle.Render("Choose Yes only if the host chose to encrypt; the two sides must match.")) + "\n\n")
		}
		b.WriteString(choice(m.encrypt, "Yes", "No") + "\n")
		b.WriteString("\n" + dimStyle.Render("y / n to choose") + "\n")

	case stepWho:
		b.WriteString(boldStyle.Render("Who may connect?") + "\n\n")
		b.WriteString(radio(!m.network, "1", "Only this computer", "safest: nobody else on the network can reach it") + "\n")
		b.WriteString(radio(m.network, "2", "Other computers on the network", "needed for a real remote connection") + "\n")
		if m.network && m.password == "" {
			b.WriteString("\n" + dangerStyle.Render("No password is set: anyone who can reach this port gets full control.") + "\n")
		}

	case stepConfirm:
		b.WriteString(boldStyle.Render("Ready to start") + "\n\n")
		b.WriteString(m.summary())
		b.WriteString("\n" + dimStyle.Render("Same thing from the command line:") + "\n")
		b.WriteString("  " + codeStyle.Render(m.cliEquivalent()) + "\n")
		b.WriteString("\n" + dimStyle.Render("After you press Enter this screen closes and the session runs in your terminal. Press Ctrl+C to stop it.") + "\n")
	}

	if m.errMsg != "" {
		b.WriteString("\n" + dangerStyle.Render("✗ "+m.errMsg) + "\n")
	}

	back := "go back"
	if m.stepIdx == 0 {
		back = "menu"
	}
	enter := "continue"
	switch st {
	case stepConfirm:
		enter = "start"
	case stepPorts:
		enter = "scan"
	}
	b.WriteString("\n" + m.rule() + "\n")
	b.WriteString(hint("Enter", enter, "Esc", back, "Ctrl+C", "quit"))
	return b.String()
}

// answersSoFar shows what was entered in earlier steps.
func (m Model) answersSoFar() string {
	md := m.mode()
	var rows []string
	label := "Address"
	if md.server {
		label = "Port"
	} else if md.scan {
		label = "Target"
	}
	rows = append(rows, fmt.Sprintf("%s %s", dimStyle.Render(label+":"), m.addr))
	for i, s := range m.steps() {
		if i >= m.stepIdx {
			break
		}
		switch s {
		case stepPorts:
			rows = append(rows, fmt.Sprintf("%s %s", dimStyle.Render("Ports:"), m.ports))
		case stepPassword:
			v := dimStyle.Render("none")
			if m.password != "" {
				v = strings.Repeat("•", len([]rune(m.password)))
			}
			rows = append(rows, fmt.Sprintf("%s %s", dimStyle.Render("Password:"), v))
		case stepEncrypt:
			rows = append(rows, fmt.Sprintf("%s %s", dimStyle.Render("Encrypted:"), yesNo(m.encrypt)))
		}
	}
	return strings.Join(rows, "\n") + "\n\n"
}

// summary describes in plain words what will happen.
func (m Model) summary() string {
	md := m.mode()
	var b strings.Builder
	line := func(label, v string) { fmt.Fprintf(&b, "  %s %s\n", dimStyle.Render(fmt.Sprintf("%-11s", label)), v) }
	line("Mode", md.title)
	if md.server {
		line("Port", m.addr)
		who := "other computers on the network"
		if md.risky && !m.network {
			who = "only this computer"
		}
		line("Reachable", who)
	} else {
		line("Connect to", m.addr)
	}
	pw := dimStyle.Render("none")
	if m.password != "" {
		pw = okStyle.Render("set")
	}
	line("Password", pw)
	if m.encrypt {
		line("Encryption", okStyle.Render("on (TLS)"))
	} else {
		line("Encryption", warnStyle.Render("off"))
	}
	if md.server && md.risky && m.network && m.password == "" {
		b.WriteString("\n  " + dangerStyle.Render("! Anyone on the network can take control of this machine. Go back and set a password.") + "\n")
	}
	if md.server && m.encrypt {
		b.WriteString("\n  " + dimStyle.Render("The certificate fingerprint will be printed when the server starts.") + "\n")
	}
	return b.String()
}

func yesNo(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func choice(yes bool, a, b string) string {
	on := accentStyle.Render("● " + a)
	off := dimStyle.Render("○ " + b)
	if !yes {
		on = dimStyle.Render("○ " + a)
		off = accentStyle.Render("● " + b)
	}
	return "  " + on + "     " + off
}

func radio(sel bool, key, title, note string) string {
	if sel {
		return fmt.Sprintf("  %s %s  %s", accentStyle.Render("●"), accentStyle.Render(key+"  "+title), dimStyle.Render(note))
	}
	return fmt.Sprintf("  %s %s  %s", dimStyle.Render("○"), dimStyle.Render(key+"  "+title), dimStyle.Render(note))
}

func (m Model) viewResult() string {
	var b strings.Builder
	b.WriteString(accentStyle.Render("Scan results for "+m.scanTitle) + "\n")
	b.WriteString(m.rule() + "\n\n")
	if len(m.scanRows) == 0 {
		b.WriteString("No open ports found in " + m.ports + ".\n")
		b.WriteString(dimStyle.Render("The host may be down, or a firewall is dropping the probes.") + "\n")
	} else {
		fmt.Fprintf(&b, "%s\n\n", okStyle.Render(fmt.Sprintf("%d open port(s)", len(m.scanRows))))
		fmt.Fprintf(&b, "  %s\n", dimStyle.Render(fmt.Sprintf("%-8s %-16s %s", "PORT", "SERVICE", "VERSION")))
		for _, r := range m.scanRows {
			fmt.Fprintf(&b, "  %-8s %-16s %s\n", fmt.Sprintf("%d/tcp", r.Port), r.Service, dimStyle.Render(r.Version))
		}
	}
	b.WriteString("\n" + m.rule() + "\n")
	b.WriteString(hint("Enter", "scan again", "Esc", "menu", "Ctrl+C", "quit"))
	return b.String()
}

func (m Model) viewHelp() string {
	var b strings.Builder
	b.WriteString(accentStyle.Render("How ncCmdExe works") + "\n" + m.rule() + "\n\n")

	b.WriteString(m.wrap("Every connection has two sides. One side is the "+okStyle.Render("host")+
		" (it waits on a port) and the other "+okStyle.Render("joins")+" it. Start the host first, then join from the other machine.") + "\n\n")

	type entry struct{ title, body string }
	for _, e := range []entry{
		{"Control another computer",
			"Host: “Share this machine's terminal”. Join: “Connect to a remote terminal”. You get a normal shell on the host; Ctrl+] disconnects."},
		{"Run commands and move files",
			"Like a terminal, but one command at a time. Handy for scripts and for file transfer with !upload and !download."},
		{"Share a screen",
			"Host streams its screen; the viewer sees it live in a browser."},
		{"Raw network connection",
			"A plain pipe with no shell: what you type goes across, replies are printed. Good for testing services."},
		{"Scan for open ports",
			"Lists which ports on a machine accept connections. Only scan machines you have permission to test."},
		{"Password, encryption and “who may connect”",
			"Hosts that let others run commands only listen on this computer unless you allow the network. A password stops strangers; encryption stops eavesdropping. Both sides must choose the same."},
	} {
		b.WriteString(boldStyle.Render(e.title) + "\n")
		b.WriteString(m.wrap(e.body) + "\n\n")
	}
	b.WriteString(dimStyle.Render("Prefer flags? Run  ncCmdExe --help  for every option.") + "\n\n")
	b.WriteString(hint("any key", "back"))
	return b.String()
}
