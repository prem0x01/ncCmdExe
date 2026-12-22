package ui

import (
	"strconv"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/prem0x01/ncCmdExe/internal/invite"
)

// ShareCard is printed once sharing has started: how the other side gets in.
// fingerprint is the certificate SHA-256, or "" without encryption.
func ShareCard(a Action, fingerprint string) string {
	host := "127.0.0.1"
	if a.Network {
		if host = lanIP(); host == "" {
			host = "127.0.0.1"
		}
	}
	return shareCard(a, fingerprint, host, lipgloss.HasDarkBackground())
}

func shareCard(a Action, fingerprint, host string, dark bool) string {
	what := map[string]string{
		KindTerminal: "Sharing this computer's terminal",
		KindCommands: "Accepting commands and files",
		KindScreen:   "Sharing this screen",
		KindRaw:      "Waiting for a connection",
	}[a.Kind]

	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	line("")
	line("  " + okStyle.Render("●") + " " + gradientText(what, len(what), dark))
	line("    " + dimStyle.Render("at "+joinHostPort(host, a.Port)))
	line("")

	in := invite.Invite{Kind: a.Kind, Host: host, Port: a.Port, PSK: a.PSK, Pin: fingerprint}
	code, err := in.Encode()
	if a.Kind == KindRaw || err != nil {
		line("  Connect from " + where(a) + " with ncCmdExe or any netcat:")
		line("")
		line("    " + accentStyle.Render("nc "+host+" "+strconv.Itoa(a.Port)))
	} else {
		line("  On " + where(a) + ", run " + boldStyle.Render("ncCmdExe") + ", choose " + boldStyle.Render("Connect") + " and paste this code:")
		line("")
		// Alone on its line and unindented, so it copies cleanly even if wrapped.
		line(accentStyle.Render(code))
		line("")
		if a.PSK != "" {
			line("  " + warnStyle.Render("The code includes the password. Send it privately."))
		} else {
			line("  " + dangerStyle.Render("No password is set: anyone who can reach this port can get in."))
		}
	}
	line("")
	line("  " + dimStyle.Render("Waiting… Ctrl+C stops."))
	return b.String()
}

func where(a Action) string {
	if a.Network {
		return "the other computer"
	}
	return "this computer"
}
