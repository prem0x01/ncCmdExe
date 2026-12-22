package ui

import (
	"net"
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"github.com/prem0x01/ncCmdExe/internal/invite"
	"github.com/prem0x01/ncCmdExe/internal/scanner"
)

var named = map[string]tea.KeyType{
	"enter": tea.KeyEnter, "esc": tea.KeyEsc, "down": tea.KeyDown, "up": tea.KeyUp, "ctrl+u": tea.KeyCtrlU,
}

// press sends keys; anything that is not a named key is typed.
func press(m Model, keys ...string) Model {
	for _, k := range keys {
		msg := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
		if t, ok := named[k]; ok {
			msg = tea.KeyMsg{Type: t}
		}
		next, _ := m.Update(msg)
		m = next.(Model)
	}
	return m
}

func newTest(t *testing.T) Model {
	t.Setenv("NCCMDEXE_NO_ANIM", "1")
	return NewModel()
}

func view(m Model) string { return ansi.Strip(m.View()) }

func TestShareIsSecureWithoutAskingAnything(t *testing.T) {
	m := press(newTest(t), "enter", "enter", "enter") // share, terminal, another computer
	if m.page != pgReview {
		t.Fatalf("three Enters should reach review, at %v", m.page)
	}
	if m.Action() != (Action{}) {
		t.Error("nothing may run before the user starts it")
	}
	m = press(m, "enter")
	a := m.Action()
	if !a.Share || a.Kind != KindTerminal || !a.Network || !a.TLS || a.Port == 0 {
		t.Errorf("action = %+v", a)
	}
	if !regexp.MustCompile(`^[a-z2-9]{4}-[a-z2-9]{4}-[a-z2-9]{4}$`).MatchString(a.PSK) {
		t.Errorf("generated password = %q", a.PSK)
	}
	if again := press(newTest(t), "enter", "enter", "enter", "enter").Action(); again.PSK == a.PSK {
		t.Error("each share needs its own password")
	}
}

func TestShareLocalOnlyAndRaw(t *testing.T) {
	a := press(newTest(t), "1", "4", "2", "enter").Action()
	if a.Kind != KindRaw || a.Network || a.TLS || a.PSK != "" {
		t.Errorf("raw, this computer only = %+v", a)
	}
}

func TestReviewSettings(t *testing.T) {
	m := press(newTest(t), "1", "1", "1")
	if strings.Contains(view(m), "Encryption ") {
		t.Error("settings should be tucked away until asked for")
	}
	m = press(m, "2") // expand; the cursor lands on Port
	m = press(m, "enter", "ctrl+u", "70000", "enter")
	if m.page != pgEdit || m.errMsg == "" {
		t.Fatalf("bad port accepted: page %v err %q", m.page, m.errMsg)
	}
	m = press(m, "ctrl+u", "5555", "enter")
	m = press(m, "3", "ctrl+u", "enter") // empty password
	m = press(m, "4")                    // encryption off
	if m.page != pgReview || m.act.Port != 5555 || m.act.PSK != "" || m.act.TLS {
		t.Fatalf("page %v act %+v", m.page, m.act)
	}
	if v := view(m); !strings.Contains(v, "anyone on the network can get in") || !strings.Contains(v, "Not encrypted") {
		t.Errorf("an open terminal share must warn:\n%s", v)
	}
}

func TestStartRefusesBusyPort(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	m := press(newTest(t), "1", "1", "1")
	m.act.Port = l.Addr().(*net.TCPAddr).Port
	m = press(m, "enter")
	if m.Action().Kind != "" || !strings.Contains(m.errMsg, "already in use") {
		t.Errorf("action %+v err %q", m.Action(), m.errMsg)
	}
}

func TestInviteAnswersEverything(t *testing.T) {
	in := invite.Invite{Kind: KindCommands, Host: "10.0.0.5", Port: 4444, PSK: "s3cret", Pin: strings.Repeat("ab", 32)}
	code, err := in.Encode()
	if err != nil {
		t.Fatal(err)
	}
	want := Action{Kind: KindCommands, Host: "10.0.0.5", Port: 4444, PSK: "s3cret", Pin: in.Pin, TLS: true}

	m := press(newTest(t), "2", code[:30], "enter")
	if m.page != pgTarget || m.errMsg == "" {
		t.Fatalf("half a code must be explained: page %v err %q", m.page, m.errMsg)
	}
	m = press(m, "ctrl+u", code, "enter")
	if v := view(m); m.page != pgReview || strings.Contains(v, "s3cret") {
		t.Errorf("page %v; the password must not be shown to the joiner:\n%s", m.page, v)
	}
	if a := press(m, "enter").Action(); a != want {
		t.Errorf("pasted: %+v, want %+v", a, want)
	}
	if a := press(newTest(t).WithTarget(code), "enter").Action(); a != want {
		t.Errorf("as an argument: %+v, want %+v", a, want)
	}
}

func TestConnectByAddress(t *testing.T) {
	a := press(newTest(t), "2", "10.0.0.5", "enter", "1", "pw", "enter", "enter").Action()
	if a != (Action{Kind: KindTerminal, Host: "10.0.0.5", Port: defaultPort, PSK: "pw", TLS: true}) {
		t.Errorf("with password: %+v", a)
	}
	a = press(newTest(t), "2", "example.com:80", "enter", "4", "enter").Action()
	if a != (Action{Kind: KindRaw, Host: "example.com", Port: 80}) {
		t.Errorf("raw: %+v", a)
	}
}

func TestResumeKeepsAnswers(t *testing.T) {
	m := press(newTest(t), "2", "h:1", "enter", "1", "pw", "enter", "enter").Resume("The password was not accepted.")
	if m.page != pgReview || m.Action().Kind != "" || !strings.Contains(view(m), "not accepted") {
		t.Fatalf("page %v action %+v", m.page, m.Action())
	}
	if a := press(m, "enter").Action(); a.Host != "h" || a.PSK != "pw" {
		t.Errorf("retry lost the answers: %+v", a)
	}
}

func TestEscWalksBackHome(t *testing.T) {
	m := press(newTest(t), "2", "h:1", "enter", "1", "pw", "enter", "2")
	for _, want := range []page{pgSecret, pgKind, pgTarget, pgHome} {
		if m = press(m, "esc"); m.page != want {
			t.Fatalf("esc went to %v, want %v", m.page, want)
		}
	}
}

func TestTypingQAndDigitsInTextFields(t *testing.T) {
	if m := press(newTest(t), "2", "q", "1", "?"); m.page != pgTarget || m.input.Value() != "q1?" {
		t.Errorf("page %v value %q", m.page, m.input.Value())
	}
}

func TestScanFlow(t *testing.T) {
	m := press(newTest(t), "3", "bad host", "enter")
	if m.page != pgScanTarget || m.errMsg == "" {
		t.Fatal("a host with a space must be rejected")
	}
	m = press(m, "ctrl+u", "192.168.1.1", "enter", "3", "99999", "enter")
	if m.page != pgScanCustom || m.errMsg == "" {
		t.Fatal("a bad port list must not start a scan")
	}
	m = press(m, "ctrl+u", "22, 80", "enter") // the returned scan command is not run
	if m.page != pgScanning || m.scanPorts != "22,80" {
		t.Fatalf("page %v ports %q", m.page, m.scanPorts)
	}
	rows := []scanner.ScanResult{{Port: 22, Service: "SSH", Version: "evil\x1b[2J\x07banner"}, {Port: 80, Service: "HTTP"}}
	next, _ := m.Update(scanDoneMsg{m.scan, rows})
	m = next.(Model)
	if m.page != pgResults {
		t.Fatalf("page %v", m.page)
	}
	if v := m.View(); strings.Contains(v, "\x1b[2J") || strings.Contains(v, "\x07") {
		t.Error("a banner must not reach the terminal with control characters")
	}
	if a := press(m, "down", "enter", "enter").Action(); a != (Action{Kind: KindRaw, Host: "192.168.1.1", Port: 80}) {
		t.Errorf("connect from results: %+v", a)
	}
}

func TestLateScanResultIsIgnored(t *testing.T) {
	m := press(newTest(t), "3", "h", "enter", "1")
	old := m.scan
	m = press(m, "esc")
	if next, _ := m.Update(scanDoneMsg{old, nil}); next.(Model).page != pgScanPorts {
		t.Error("a result arriving after the user left must not change the page")
	}
}

func TestEveryPageFitsTheTerminal(t *testing.T) {
	flows := map[string][]string{
		"home": nil, "share": {"1"}, "reach": {"1", "1"}, "review": {"1", "1", "1"}, "settings": {"1", "2", "1", "2"},
		"target": {"2"}, "kind": {"2", "h", "enter"}, "secret": {"2", "h", "enter", "1"}, "scan": {"3", "h", "enter"},
		"scanning": {"3", "h", "enter", "1"}, "help": {"?"},
	}
	for name, keys := range flows {
		for _, size := range [][2]int{{120, 50}, {80, 24}, {60, 16}, {40, 10}} {
			next, _ := press(newTest(t), keys...).Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			v := view(next.(Model))
			lines := strings.Split(v, "\n")
			if len(lines) > size[1] {
				t.Errorf("%s at %v is %d lines tall", name, size, len(lines))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > size[0] {
					t.Errorf("%s at %v overflows: %q", name, size, l)
				}
			}
			if m := next.(Model); m.options() != nil && !strings.Contains(v, "▌ ") {
				t.Errorf("%s at %v hides the selected row", name, size)
			}
		}
	}
}

func TestIntroCanBeSkippedByAKey(t *testing.T) {
	t.Setenv("NCCMDEXE_NO_ANIM", "")
	if m := press(NewModel(), "2"); m.page != pgTarget || m.frame < introTicks {
		t.Errorf("a key during the intro must both skip it and count: page %v frame %d", m.page, m.frame)
	}
}

func TestShareCardCodeWorks(t *testing.T) {
	a := Action{Share: true, Kind: KindScreen, Port: 4444, PSK: "pw", TLS: true, Network: true}
	fp := strings.Repeat("cd", 32)
	for _, l := range strings.Split(ansi.Strip(shareCard(a, fp, "10.0.0.9", true)), "\n") {
		if invite.Looks(l) {
			in, err := invite.Decode(l)
			if err != nil || in != (invite.Invite{Kind: KindScreen, Host: "10.0.0.9", Port: 4444, PSK: "pw", Pin: fp}) {
				t.Errorf("decoded %+v, %v", in, err)
			}
			return
		}
	}
	t.Error("no invite code on the card")
}

func TestParseTarget(t *testing.T) {
	for in, want := range map[string]string{
		"example.com": "example.com:4444", "h:80": "h:80", "::1": "[::1]:4444", "[::1]:80": "[::1]:80", " 10.0.0.1:1 ": "10.0.0.1:1",
	} {
		h, p, err := parseTarget(in)
		if err != nil || joinHostPort(h, p) != want {
			t.Errorf("parseTarget(%q) = %s, %v; want %s", in, joinHostPort(h, p), err, want)
		}
	}
	for _, in := range []string{"", ":80", "h:", "h:0", "two words", "x\x1b[2J:80"} {
		if _, _, err := parseTarget(in); err == nil {
			t.Errorf("parseTarget(%q) accepted", in)
		}
	}
}
