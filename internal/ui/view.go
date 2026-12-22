package ui

import (
	"fmt"
	"sort"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/prem0x01/ncCmdExe/internal/scanner"
)

const maxWidth = 72

// View implements tea.Model. It drops decoration step by step until the page
// fits the terminal, so the choices themselves are always visible.
func (m Model) View() string {
	if m.done {
		return ""
	}
	var lines []string
	for _, lv := range []detail{full, noLogo, compact} {
		lines = strings.Split(m.render(lv), "\n")
		if len(lines) <= m.height {
			break
		}
	}
	lines = m.crop(lines)

	pad := ""
	if extra := m.width - m.contentWidth(); extra > 4 {
		pad = strings.Repeat(" ", min(extra/2, 24))
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(pad+l, m.width, "")
	}
	return strings.Join(lines, "\n")
}

type detail int

const (
	full    detail = iota
	noLogo         // one-line title instead of the logo
	compact        // no diagram, descriptions only for the selected row
)

func (m Model) contentWidth() int { return max(min(m.width-4, maxWidth), 20) }

// crop keeps the last line (keys) and the part of the page around the selected
// row when even the compact page is too tall.
func (m Model) crop(lines []string) []string {
	if len(lines) <= m.height || m.height < 3 {
		return lines
	}
	focus := 0
	for i, l := range lines {
		if s := ansi.Strip(l); strings.HasPrefix(s, "▌") || strings.HasPrefix(s, "❯") {
			focus = i
		}
	}
	avail := m.height - 1
	start := min(max(focus-avail/2, 0), len(lines)-1-avail)
	return append(append([]string(nil), lines[start:start+avail]...), lines[len(lines)-1])
}

func (m Model) wrap(s string, st lipgloss.Style) string {
	return st.Width(m.contentWidth()).Render(s)
}

func (m Model) render(lv detail) string {
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }

	if lv == full {
		line("")
		line(renderLogo(m.frame, m.dark))
		line("")
	} else {
		line(gradientText("ncCmdExe", 8, m.dark))
	}

	if m.page == pgHelp {
		b.WriteString(m.viewHelp())
		return b.String()
	}

	if c := m.crumbs(); c != "" {
		line(c)
		line("")
	}
	title, sub := m.heading()
	line(boldStyle.Render(typed(title, m.frame-m.pageFrame)))
	if sub != "" {
		line(m.wrap(sub, dimStyle))
	}
	line("")

	switch {
	case m.page == pgScanning:
		b.WriteString(m.viewScanning(lv))
	case m.page == pgReview:
		b.WriteString(m.viewReview(lv))
	case m.typing():
		in := m.input
		in.Width = m.contentWidth() - 4
		line(in.View())
	default:
		b.WriteString(m.viewOptions(lv))
	}

	if m.errMsg != "" {
		line("")
		line(m.wrap("✗ "+strings.ToUpper(m.errMsg[:1])+m.errMsg[1:], dangerStyle))
	}
	line("")
	b.WriteString(m.footer())
	return b.String()
}

// crumbs shows the answers so far: "Share › Terminal › Network".
func (m Model) crumbs() string {
	var parts []string
	switch {
	case m.page == pgHome:
		return ""
	case m.page >= pgScanTarget && m.page <= pgResults:
		parts = append(parts, "Scan")
		if m.page > pgScanTarget {
			parts = append(parts, m.scanHost)
		}
	case m.act.Share:
		parts = append(parts, "Share")
		if m.page != pgShare {
			parts = append(parts, kindTitle(m.act.Kind))
		}
	default:
		parts = append(parts, "Connect")
		if m.page != pgTarget {
			parts = append(parts, joinHostPort(m.act.Host, m.act.Port))
		}
		if m.page != pgTarget && m.page != pgKind {
			parts = append(parts, kindTitle(m.act.Kind))
		}
	}
	for i := range parts {
		if i == len(parts)-1 {
			parts[i] = accentStyle.Render(parts[i])
		} else {
			parts[i] = dimStyle.Render(parts[i])
		}
	}
	return strings.Join(parts, faintStyle.Render(" › "))
}

func (m Model) heading() (title, sub string) {
	switch m.page {
	case pgHome:
		return "What do you want to do?", ""
	case pgShare:
		return "What do you want to share?", ""
	case pgReach:
		return "Who will connect?", ""
	case pgTarget:
		return "Where to?", "Paste the invite code you were sent. No code? Type the address."
	case pgKind:
		return "What is running there?", "Pick what the other side is sharing."
	case pgSecret:
		return "What is the password?", "Ask the person sharing. Press Enter if there is none."
	case pgReview:
		if m.act.Share {
			return "Ready to share", ""
		}
		return "Ready to connect", ""
	case pgEdit:
		switch m.edit {
		case "port":
			return "Which port?", "Any free number from 1024 to 65535 works."
		case "password":
			return "Set the password", "Both sides must use the same one."
		}
		return "Which address?", ""
	case pgScanTarget:
		return "Which machine?", "Host name or IP. Only scan machines you have permission to test."
	case pgScanPorts:
		return "Which ports?", ""
	case pgScanCustom:
		return "Which ports?", "Separate with commas, or use a range."
	case pgScanning:
		return "Scanning…", ""
	case pgResults:
		switch n := len(m.scanRows); n {
		case 0:
			return "No open ports found", "The machine may be off, or a firewall is dropping the probes."
		case 1:
			return "1 open port", "Press Enter to connect to it."
		default:
			return fmt.Sprintf("%d open ports", n), "Press Enter to connect to one."
		}
	}
	return "", ""
}

func (m Model) viewOptions(lv detail) string {
	var b strings.Builder
	cur := m.cursor[m.page]
	for i, o := range m.options() {
		val := ""
		if o.value != "" {
			val = "  " + dimStyle.Render(ansi.Truncate(o.value, max(m.contentWidth()-lipgloss.Width(o.title)-6, 0), "…"))
		}
		if i == cur {
			b.WriteString(pinkStyle.Render("▌ ") + accentStyle.Render(o.title) + val + "\n")
		} else {
			b.WriteString("  " + o.title + val + "\n")
		}
		if o.desc != "" && (lv < compact || i == cur) {
			edge := "  "
			if i == cur {
				edge = pinkStyle.Render("▌ ")
			}
			b.WriteString(edge + dimStyle.Render(o.desc) + "\n")
			if lv < compact && i < len(m.options())-1 {
				b.WriteString("\n")
			}
		}
	}
	return b.String()
}

func (m Model) viewReview(lv detail) string {
	var b strings.Builder
	here, there := boldStyle.Render("this computer"), boldStyle.Render("other computer")
	if !m.act.Share {
		there = boldStyle.Render(ansi.Truncate(m.act.Host, 28, "…"))
	} else if !m.act.Network {
		there = boldStyle.Render("also this computer")
	}
	if lv < compact {
		n := max(min(m.contentWidth()-lipgloss.Width(here)-lipgloss.Width(there)-4, 24), 4)
		if m.act.Share {
			b.WriteString(wire(there, here, m.frame, n))
		} else {
			b.WriteString(wire(here, there, m.frame, n))
		}
		b.WriteString("\n\n")
	}
	for _, f := range m.facts() {
		b.WriteString(m.wrap(f, lipgloss.NewStyle()) + "\n")
	}
	b.WriteString("\n" + m.viewOptions(lv))
	return b.String()
}

// facts states in plain words what is about to happen and how safe it is.
func (m Model) facts() []string {
	a := m.act
	ok := func(s string) string { return okStyle.Render("✓ ") + s }
	warn := func(s string) string { return warnStyle.Render("! " + s) }
	var out []string

	if a.Share {
		out = append(out, map[string]string{
			KindTerminal: "The other side gets a full shell as your user.",
			KindCommands: "The other side can run commands and read or write files as your user.",
			KindScreen:   "The other side sees your whole screen, notifications included.",
			KindRaw:      "Whatever connects can exchange text with you. Nothing is run.",
		}[a.Kind])
	} else {
		out = append(out, map[string]string{
			KindTerminal: "You get a full shell there. Ctrl+] disconnects.",
			KindCommands: "Type a command to run it there. !help lists file transfer.",
			KindScreen:   "The live view opens in your browser. Ctrl+C stops it.",
			KindRaw:      "What you type is sent, replies are shown. Ctrl+C stops it.",
		}[a.Kind])
	}
	out = append(out, "")

	switch {
	case a.TLS && a.Pin != "":
		out = append(out, ok("Encrypted, and the other computer's identity will be checked"))
	case a.TLS:
		out = append(out, ok("Encrypted"))
	default:
		out = append(out, warn("Not encrypted: others on the network can read the traffic"))
	}
	switch {
	case a.PSK != "" && a.Share:
		out = append(out, ok("Password protected"))
	case a.PSK != "":
		out = append(out, ok("Password filled in"))
	case a.Share && a.Network && a.Kind != KindRaw:
		out = append(out, dangerStyle.Render("! No password: anyone on the network can get in"))
	case a.Share && a.Kind != KindRaw:
		out = append(out, warn("No password"))
	}
	if a.Share && !a.Network {
		out = append(out, ok("Only reachable from this computer"))
	}
	return out
}

func (m Model) viewScanning(lv detail) string {
	done, total, open := m.scan.snapshot()
	pct := 0
	if total > 0 {
		pct = done * 100 / total
	}
	var b strings.Builder
	spin := []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[m.frame%10]
	fmt.Fprintf(&b, "%s %s %3d%%\n", pinkStyle.Render(string(spin)), bar(done, total, min(m.contentWidth()-8, 44), m.dark), pct)
	fmt.Fprintf(&b, "%s\n\n", dimStyle.Render(fmt.Sprintf("  %d of %d ports, %d open", done, total, len(open))))
	show := 6
	if lv == compact {
		show = 3
	}
	if len(open) > show {
		open = open[len(open)-show:]
	}
	for _, r := range open {
		fmt.Fprintf(&b, "  %s %-6d %s\n", okStyle.Render("●"), r.Port, r.Service)
	}
	return b.String()
}

func (m Model) viewHelp() string {
	var b strings.Builder
	b.WriteString(boldStyle.Render("How it works") + "\n\n")
	for _, s := range []string{
		"1. On the computer you want to reach, choose Share. It shows an invite code.",
		"2. On the other computer, choose Connect and paste the code.",
	} {
		b.WriteString(m.wrap(s, lipgloss.NewStyle()) + "\n")
	}
	b.WriteString("\n" + m.wrap("The code holds the address, the password and the computer's fingerprint. Anyone who has it can get in while sharing is on, so send it privately.", dimStyle) + "\n\n")
	b.WriteString(m.wrap("Both computers must be on the same network or VPN. For scripts, ncCmdExe --help lists every flag.", dimStyle) + "\n\n")
	b.WriteString(hint("any key", "back"))
	return b.String()
}

func (m Model) footer() string {
	esc := "back"
	switch {
	case m.page == pgHome:
		return hint("↑↓", "move", "enter", "select", "?", "help", "q", "quit")
	case m.page == pgScanning:
		return hint("esc", "stop")
	case m.page == pgResults && len(m.scanRows) == 0:
		return hint("r", "scan again", "esc", esc)
	case m.page == pgResults:
		return hint("↑↓", "move", "enter", "connect", "r", "scan again", "esc", esc)
	case m.typing():
		return hint("enter", "continue", "esc", esc)
	}
	return hint("↑↓", "move", "enter", "select", "esc", esc)
}

func hint(pairs ...string) string {
	var out []string
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, accentStyle.Render(pairs[i])+" "+dimStyle.Render(pairs[i+1]))
	}
	return strings.Join(out, faintStyle.Render("  ·  "))
}

func sortByPort(rows []scanner.ScanResult) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Port < rows[j].Port })
}
