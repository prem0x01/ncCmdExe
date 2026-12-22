package ui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// Adaptive colours: readable on both light and dark terminals.
var (
	colAccent = lipgloss.AdaptiveColor{Light: "#0969DA", Dark: "#4CC9F0"}
	colPink   = lipgloss.AdaptiveColor{Light: "#BF3989", Dark: "#F472D0"}
	colWarn   = lipgloss.AdaptiveColor{Light: "#9A6700", Dark: "#E3B341"}
	colDanger = lipgloss.AdaptiveColor{Light: "#CF222E", Dark: "#FF7B72"}
	colOK     = lipgloss.AdaptiveColor{Light: "#1A7F37", Dark: "#3FB950"}
	colDim    = lipgloss.AdaptiveColor{Light: "#6E7781", Dark: "#8B949E"}
	colFaint  = lipgloss.AdaptiveColor{Light: "#C4CAD1", Dark: "#3D444D"}

	boldStyle   = lipgloss.NewStyle().Bold(true)
	accentStyle = lipgloss.NewStyle().Foreground(colAccent).Bold(true)
	pinkStyle   = lipgloss.NewStyle().Foreground(colPink).Bold(true)
	warnStyle   = lipgloss.NewStyle().Foreground(colWarn)
	dangerStyle = lipgloss.NewStyle().Foreground(colDanger).Bold(true)
	okStyle     = lipgloss.NewStyle().Foreground(colOK).Bold(true)
	dimStyle    = lipgloss.NewStyle().Foreground(colDim)
	faintStyle  = lipgloss.NewStyle().Foreground(colFaint)
)

// gradient stops: cyan → violet → pink.
var (
	gradDark  = [][3]int{{0x4C, 0xC9, 0xF0}, {0x8B, 0x7C, 0xF8}, {0xF4, 0x72, 0xD0}}
	gradLight = [][3]int{{0x09, 0x69, 0xDA}, {0x6E, 0x40, 0xC9}, {0xBF, 0x39, 0x89}}
)

func gradColor(t float64, dark bool) lipgloss.Color {
	stops := gradLight
	if dark {
		stops = gradDark
	}
	t = min(max(t, 0), 1) * float64(len(stops)-1)
	i := min(int(t), len(stops)-2)
	f := t - float64(i)
	mix := func(k int) int { return stops[i][k] + int(f*float64(stops[i+1][k]-stops[i][k])) }
	return lipgloss.Color(fmt.Sprintf("#%02X%02X%02X", mix(0), mix(1), mix(2)))
}

// gradientText colours s from left to right as if it were total cells wide.
func gradientText(s string, total int, dark bool) string {
	var b strings.Builder
	for i, r := range []rune(s) {
		if r == ' ' {
			b.WriteRune(r)
			continue
		}
		t := float64(i) / float64(max(total-1, 1))
		b.WriteString(lipgloss.NewStyle().Foreground(gradColor(t, dark)).Render(string(r)))
	}
	return b.String()
}

var logo = []string{
	"╔╗╔ ╔═╗ ╔═╗ ╔╦╗ ╔╦╗ ╔═╗ ═╗ ╦ ╔═╗",
	"║║║ ║   ║   ║║║  ║║ ║╣  ╔╩╦╝ ║╣ ",
	"╝╚╝ ╚═╝ ╚═╝ ╩ ╩ ═╩╝ ╚═╝ ╩ ╚═ ╚═╝",
}

const (
	logoWidth  = 32
	introTicks = 18 // frames until the logo has fully resolved
)

// renderLogo draws the logo at a given intro frame: characters resolve from
// left to right out of a band of noise.
func renderLogo(frame int, dark bool) string {
	noise := []rune("▓▒░<>/\\|=+*#")
	solid := frame * (logoWidth + 10) / introTicks
	rows := make([]string, len(logo))
	for i, row := range logo {
		cells := []rune(row)
		for x := range cells {
			switch {
			case x < solid-10 || frame >= introTicks:
			case x < solid:
				cells[x] = noise[rand.IntN(len(noise))]
			default:
				cells[x] = ' '
			}
		}
		rows[i] = gradientText(string(cells), logoWidth, dark)
	}
	return strings.Join(rows, "\n")
}

// wire draws "a ━━●━━▶ b" with a pulse travelling towards the arrow.
func wire(from, to string, frame, length int) string {
	pos := frame % (length + 4)
	var b strings.Builder
	for i := 0; i < length; i++ {
		switch d := pos - i; {
		case d == 0:
			b.WriteString(pinkStyle.Render("●"))
		case d > 0 && d <= 3:
			b.WriteString(accentStyle.Render("━"))
		default:
			b.WriteString(faintStyle.Render("━"))
		}
	}
	return from + " " + b.String() + accentStyle.Render("▶") + " " + to
}

// bar is a gradient progress bar.
func bar(done, total, width int, dark bool) string {
	n := 0
	if total > 0 {
		n = done * width / total
	}
	return gradientText(strings.Repeat("█", n), width, dark) + faintStyle.Render(strings.Repeat("░", width-n))
}

// typed reveals s progressively, for the headline of each screen.
func typed(s string, frame int) string {
	r := []rune(s)
	if n := frame * 3; n < len(r) {
		return string(r[:n]) + "▌"
	}
	return s
}

// animationsOff lets people (and slow links) opt out of movement.
func animationsOff() bool { return os.Getenv("NCCMDEXE_NO_ANIM") != "" }
