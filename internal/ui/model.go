// Package ui is the guided interface shown when ncCmdExe runs without a mode
// flag. It asks one small question per screen and returns an Action.
package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/prem0x01/ncCmdExe/internal/invite"
	"github.com/prem0x01/ncCmdExe/internal/scanner"
)

// What can be shared or joined.
const (
	KindTerminal = "terminal"
	KindCommands = "commands"
	KindScreen   = "screen"
	KindRaw      = "raw"
)

// Action is what the user decided to do. Kind is "" if they quit.
type Action struct {
	Share bool // wait for others (true) or connect out (false)
	Kind  string
	Host  string // connect only
	Port  int

	PSK     string // shared password, "" = none
	TLS     bool   // encrypt the connection
	Pin     string // connect: expected certificate fingerprint, from an invite
	Network bool   // share: accept connections from other computers
}

// page is one screen of the flow:
//
//	home ─ share ─ reach ─ review ─▶ start
//	     ├ target ─(invite)─ review ─▶ start
//	     │        └(address)─ kind ─ secret ─ review ─▶ start
//	     └ scan target ─ ports ─ scanning ─ results ─ secret…
type page int

const (
	pgHome page = iota
	pgShare
	pgReach
	pgTarget
	pgKind
	pgSecret
	pgReview
	pgEdit
	pgScanTarget
	pgScanPorts
	pgScanCustom
	pgScanning
	pgResults
	pgHelp
	numPages
)

// option is one row of a list page.
type option struct {
	id    string
	title string
	desc  string
	value string // shown on the right (settings)
}

var kindOptions = []option{
	{id: KindTerminal, title: "Terminal", desc: "A full live shell"},
	{id: KindCommands, title: "Commands & files", desc: "Run commands one at a time, upload and download files"},
	{id: KindScreen, title: "Screen", desc: "Live view in a browser"},
	{id: KindRaw, title: "Raw connection", desc: "A plain TCP pipe, like classic netcat"},
}

func kindTitle(kind string) string {
	for _, o := range kindOptions {
		if o.id == kind {
			return o.title
		}
	}
	return kind
}

// Model is the bubbletea model for the whole flow.
type Model struct {
	page    page
	history []page // for Esc
	cursor  [numPages]int

	input textinput.Model
	edit  string // which setting pgEdit changes

	act      Action
	invited  bool // answers came from an invite code
	settings bool // review: settings are expanded
	done     bool // the user pressed start

	errMsg string

	scanHost  string
	scanPorts string
	scan      *scanState
	scanRows  []scanner.ScanResult

	frame     int // animation clock
	pageFrame int // clock value when the current page opened
	still     bool
	dark      bool

	width, height int
}

// NewModel starts at the home screen.
func NewModel() Model {
	ti := textinput.New()
	ti.Prompt = "❯ "
	ti.PromptStyle = pinkStyle
	ti.Focus()
	m := Model{input: ti, width: 80, height: 24, still: animationsOff(), dark: lipgloss.HasDarkBackground()}
	if m.still {
		m.frame = 1 << 20 // every animation is already finished
	}
	return m
}

// Action returns what to run, or the zero Action if the user quit.
func (m Model) Action() Action {
	if !m.done {
		return Action{}
	}
	return m.act
}

// WithTarget starts from something given on the command line: an invite code
// or an address.
func (m Model) WithTarget(s string) Model {
	m.go_(pgTarget)
	m.input.SetValue(s)
	return m.submitTarget()
}

// Resume reopens the review screen after an attempt failed, with the answers
// kept so they can be corrected.
func (m Model) Resume(problem string) Model {
	m.done = false
	m.frame, m.pageFrame = max(m.frame, introTicks), 0
	m.errMsg = problem
	return m
}

// ── navigation ────────────────────────────────────────────────────────────────

// go_ opens p, remembering the current page for Esc.
func (m *Model) go_(p page) {
	m.history = append(append([]page(nil), m.history...), m.page)
	m.open(p)
}

func (m *Model) back() {
	if len(m.history) == 0 {
		return
	}
	p := m.history[len(m.history)-1]
	m.history = m.history[:len(m.history)-1]
	m.open(p)
}

// open shows p and prepares its text field.
func (m *Model) open(p page) {
	m.page, m.errMsg = p, ""
	m.pageFrame = m.frame
	if m.still {
		m.pageFrame = 0
	}

	m.input.EchoMode = textinput.EchoNormal
	set := func(value, placeholder string) {
		m.input.SetValue(value)
		m.input.Placeholder = placeholder
		m.input.CursorEnd()
	}
	switch p {
	case pgTarget:
		set("", "invite code, or address like 192.168.1.20:4444")
	case pgSecret:
		set(m.act.PSK, "leave empty if there is none")
		m.hideInput()
	case pgScanTarget:
		set(m.scanHost, "192.168.1.1")
	case pgScanCustom:
		set("", "22,80,443 or 8000-9000")
	case pgEdit:
		switch m.edit {
		case "port":
			set(strconv.Itoa(m.act.Port), strconv.Itoa(defaultPort))
		case "password":
			set(m.act.PSK, "empty = no password")
			if !m.act.Share {
				m.hideInput()
			}
		case "address":
			set(joinHostPort(m.act.Host, m.act.Port), "192.168.1.20:4444")
		}
	}
}

func (m *Model) hideInput() {
	m.input.EchoMode = textinput.EchoPassword
	m.input.EchoCharacter = '•'
}

func (m Model) typing() bool {
	switch m.page {
	case pgTarget, pgSecret, pgEdit, pgScanTarget, pgScanCustom:
		return true
	}
	return false
}

// options returns the rows of the current list page.
func (m Model) options() []option {
	switch m.page {
	case pgHome:
		return []option{
			{id: "share", title: "Share this computer", desc: "Its terminal, files or screen. You get a code to send."},
			{id: "connect", title: "Connect to a computer", desc: "Paste a code someone sent you, or type an address."},
			{id: "scan", title: "Scan for open ports", desc: "See which services a machine is running."},
		}
	case pgShare, pgKind:
		return kindOptions
	case pgReach:
		who := "On your network, with the code you will get"
		if m.act.Kind == KindRaw {
			who = "Anyone on your network"
		}
		return []option{
			{id: "network", title: "Another computer", desc: who},
			{id: "local", title: "Only this computer", desc: "For testing, or through an SSH tunnel"},
		}
	case pgScanPorts:
		return []option{
			{id: "1-1000", title: "Common ports", desc: "1–1000, usually done in seconds"},
			{id: "1-65535", title: "Every port", desc: "1–65535, can take several minutes"},
			{id: "custom", title: "Let me choose", desc: "A list or a range"},
		}
	case pgReview:
		return m.reviewOptions()
	case pgResults:
		out := make([]option, 0, len(m.scanRows))
		for _, r := range m.scanRows {
			out = append(out, option{id: strconv.Itoa(r.Port), title: fmt.Sprintf("%-6d %s", r.Port, r.Service), value: clean(r.Version)})
		}
		return out
	}
	return nil
}

func (m Model) reviewOptions() []option {
	start := option{id: "start", title: "Connect"}
	if m.act.Share {
		start.title = "Start sharing"
	}
	if !m.settings {
		return []option{start, {id: "settings", title: "Change settings"}}
	}
	onOff := "off"
	if m.act.TLS {
		onOff = "on"
	}
	opts := []option{start}
	if m.act.Share {
		opts = append(opts, option{id: "port", title: "Port       ", value: strconv.Itoa(m.act.Port)})
	} else {
		opts = append(opts, option{id: "address", title: "Address    ", value: joinHostPort(m.act.Host, m.act.Port)})
	}
	return append(opts,
		option{id: "password", title: "Password   ", value: m.passwordText()},
		option{id: "encryption", title: "Encryption ", value: onOff})
}

// passwordText shows a generated or chosen password only to the person sharing,
// who may need to read it out.
func (m Model) passwordText() string {
	switch {
	case m.act.PSK == "":
		return "none"
	case m.act.Share:
		return m.act.PSK
	}
	return "••••••••"
}

// ── update ────────────────────────────────────────────────────────────────────

type tickMsg struct{}

func (m Model) animating() bool {
	return m.page == pgScanning || (!m.still && (m.frame < introTicks || m.frame-m.pageFrame < 24))
}

// tick runs fast while something is moving and slowly otherwise.
func (m Model) tick() tea.Cmd {
	d := 140 * time.Millisecond
	if m.animating() {
		d = 45 * time.Millisecond
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return tickMsg{} })
}

// Init implements tea.Model.
func (m Model) Init() tea.Cmd { return tea.Batch(m.tick(), textinput.Blink) }

// Update implements tea.Model.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tickMsg:
		m.frame++
		return m, m.tick()

	case scanDoneMsg:
		if msg.scan != m.scan || m.page != pgScanning {
			return m, nil // the user left; drop the late result
		}
		m.scanRows = msg.rows
		m.cursor[pgResults] = 0
		m.open(pgResults) // not go_: Esc from results skips the progress screen
		return m, nil

	case tea.KeyMsg:
		return m.key(msg)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg) // cursor blink
	return m, cmd
}

func (m Model) key(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	k := msg.String()
	if k == "ctrl+c" {
		m.stopScan()
		return m, tea.Quit
	}
	if !m.still && m.frame < introTicks {
		m.frame, m.pageFrame = introTicks, introTicks // any key skips the intro, and still counts
	}
	if k == "esc" {
		if m.page == pgHome {
			return m, tea.Quit
		}
		m.stopScan()
		m.back()
		return m, nil
	}
	if m.page == pgHelp {
		m.back()
		return m, nil
	}
	if m.typing() {
		if k == "enter" {
			return m.submitText()
		}
		m.errMsg = ""
		var cmd tea.Cmd
		m.input, cmd = m.input.Update(msg)
		return m, cmd
	}

	opts := m.options()
	cur := &m.cursor[m.page]
	switch k {
	case "q":
		if m.page == pgHome {
			return m, tea.Quit
		}
	case "?":
		m.go_(pgHelp)
	case "r":
		if m.page == pgResults {
			return m.startScan()
		}
	case "up", "k", "shift+tab":
		if len(opts) > 0 {
			*cur = (*cur + len(opts) - 1) % len(opts)
		}
	case "down", "j", "tab":
		if len(opts) > 0 {
			*cur = (*cur + 1) % len(opts)
		}
	case "enter", " ":
		if *cur < len(opts) {
			return m.choose(opts[*cur].id)
		}
	default:
		// Number keys pick a row directly, except in scan results where the
		// rows are themselves numbers.
		if n, err := strconv.Atoi(k); err == nil && n >= 1 && n <= len(opts) && m.page != pgResults {
			*cur = n - 1
			return m.choose(opts[n-1].id)
		}
	}
	return m, nil
}

// choose handles Enter on a list page.
func (m Model) choose(id string) (tea.Model, tea.Cmd) {
	switch m.page {
	case pgHome:
		m.act, m.invited, m.settings = Action{}, false, false
		m.cursor = [numPages]int{pgHome: m.cursor[pgHome]}
		switch id {
		case "share":
			m.act.Share = true
			m.go_(pgShare)
		case "connect":
			m.go_(pgTarget)
		case "scan":
			m.go_(pgScanTarget)
		}

	case pgShare:
		if m.act.Kind != id {
			// Everything is decided for the user and can be changed on review.
			// A raw pipe must work with any tool, so it stays plain.
			m.act.Kind, m.act.PSK, m.act.TLS = id, "", false
			if id != KindRaw {
				m.act.PSK, m.act.TLS = newPassword(), true
			}
		}
		if m.act.Port == 0 {
			m.act.Port = pickPort()
		}
		m.go_(pgReach)

	case pgReach:
		m.act.Network = id == "network"
		m.toReview()

	case pgKind:
		m.act.Kind = id
		if id == KindRaw {
			m.act.PSK, m.act.TLS = "", false
			m.toReview()
		} else {
			m.go_(pgSecret)
		}

	case pgScanPorts:
		if id == "custom" {
			m.go_(pgScanCustom)
			return m, nil
		}
		m.scanPorts = id
		return m.startScan()

	case pgResults:
		m.act = Action{Kind: KindRaw, Host: m.scanHost}
		m.act.Port, _ = strconv.Atoi(id)
		m.invited, m.settings = false, false
		m.toReview()

	case pgReview:
		m.errMsg = ""
		switch id {
		case "start":
			if m.act.Share && !portFree(m.act.Port) {
				m.errMsg = fmt.Sprintf("Port %d is already in use on this computer. Pick another under settings.", m.act.Port)
				m.settings = true
				return m, nil
			}
			m.done = true
			return m, tea.Quit
		case "settings":
			m.settings = true // the cursor now sits on the first setting
		case "encryption":
			m.act.TLS = !m.act.TLS
		default:
			m.edit = id
			m.go_(pgEdit)
		}
	}
	return m, nil
}

func (m *Model) toReview() {
	m.cursor[pgReview] = 0
	m.go_(pgReview)
}

// submitText handles Enter on a text page.
func (m Model) submitText() (tea.Model, tea.Cmd) {
	raw := m.input.Value()
	v := strings.TrimSpace(raw)
	fail := func(err error) (tea.Model, tea.Cmd) {
		m.errMsg = err.Error()
		return m, nil
	}
	switch m.page {
	case pgTarget:
		return m.submitTarget(), nil

	case pgSecret:
		m.act.PSK = raw // spaces may be part of the password
		// The sharing side turns both on together, so one answer settles both.
		m.act.TLS = raw != ""
		m.toReview()

	case pgEdit:
		switch m.edit {
		case "port":
			p, err := parsePort(v)
			if err != nil {
				return fail(err)
			}
			m.act.Port = p
		case "password":
			if len(raw) > 255 {
				return fail(fmt.Errorf("use at most 255 characters"))
			}
			m.act.PSK = raw
		case "address":
			h, p, err := parseTarget(v)
			if err != nil {
				return fail(err)
			}
			m.act.Host, m.act.Port = h, p
		}
		m.back()

	case pgScanTarget:
		h := strings.Trim(v, "[]")
		if err := checkHost(h); err != nil {
			return fail(err)
		}
		m.scanHost = h
		m.go_(pgScanPorts)

	case pgScanCustom:
		if err := validatePortList(v); err != nil {
			return fail(err)
		}
		m.scanPorts = strings.ReplaceAll(v, " ", "")
		return m.startScan()
	}
	return m, nil
}

// submitTarget accepts either an invite code (nothing more to ask) or an
// address (ask what is there).
func (m Model) submitTarget() Model {
	v := m.input.Value()
	if invite.Looks(v) {
		in, err := invite.Decode(v)
		if err != nil {
			m.errMsg = err.Error()
			return m
		}
		m.act = Action{Kind: in.Kind, Host: in.Host, Port: in.Port, PSK: in.PSK, Pin: in.Pin, TLS: in.Pin != ""}
		m.invited = true
		m.toReview()
		return m
	}
	h, p, err := parseTarget(v)
	if err != nil {
		m.errMsg = err.Error()
		return m
	}
	m.act = Action{Host: h, Port: p}
	m.invited = false
	m.go_(pgKind)
	return m
}

func joinHostPort(host string, port int) string {
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return host + ":" + strconv.Itoa(port)
}

// ── scanning ──────────────────────────────────────────────────────────────────

// scanState is shared between the scan goroutine and the view.
type scanState struct {
	cancel context.CancelFunc

	mu          sync.Mutex
	done, total int
	open        []scanner.ScanResult
}

func (s *scanState) snapshot() (done, total int, open []scanner.ScanResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.done, s.total, append([]scanner.ScanResult(nil), s.open...)
}

type scanDoneMsg struct {
	scan *scanState
	rows []scanner.ScanResult
}

func (m Model) startScan() (tea.Model, tea.Cmd) {
	ctx, cancel := context.WithCancel(context.Background())
	st := &scanState{cancel: cancel}
	m.scan = st
	if m.page == pgResults { // scanning again: results are replaced
		m.open(pgScanning)
	} else {
		m.go_(pgScanning)
	}
	host, ports := m.scanHost, m.scanPorts
	return m, func() tea.Msg {
		sc := scanner.New(scanner.ScannerConfig{
			Timeout:        1500 * time.Millisecond,
			Version:        true,
			MaxWorkers:     200,
			SKipHostDomain: true,
		})
		rows := sc.ScanLive(ctx, host, ports, func(done, total int, open *scanner.ScanResult) {
			st.mu.Lock()
			defer st.mu.Unlock()
			st.done, st.total = done, total
			if open != nil {
				st.open = append(st.open, *open)
			}
		})
		sortByPort(rows)
		return scanDoneMsg{st, rows}
	}
}

func (m *Model) stopScan() {
	if m.scan != nil {
		m.scan.cancel()
	}
}
