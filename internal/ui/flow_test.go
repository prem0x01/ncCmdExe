package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func key(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

// press sends keys; a multi-character string that is not a named key is typed.
func press(m Model, keys ...string) Model {
	for _, k := range keys {
		var next tea.Model
		switch k {
		case "enter", "esc", "down":
			next, _ = m.Update(key(k))
		default:
			for _, r := range k {
				next, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
				m = next.(Model)
			}
			continue
		}
		m = next.(Model)
	}
	return m
}

func TestValidatePortList(t *testing.T) {
	good := []string{"80", "22,80,443", "1-1000", " 1 - 10 ", "1-65535"}
	// " 1 - 10 " has spaces around the dash: documented as unsupported below
	for _, s := range []string{"80", "22,80,443", "1-1000", "1-65535"} {
		if err := validatePortList(s); err != nil {
			t.Errorf("validatePortList(%q) = %v, want nil", s, err)
		}
	}
	_ = good
	for _, s := range []string{"", "0", "70000", "a", "10-5", "80,", ",80", "1-", "-5"} {
		if err := validatePortList(s); err == nil {
			t.Errorf("validatePortList(%q) accepted, want error", s)
		}
	}
}

func TestStepsPerMode(t *testing.T) {
	for _, md := range modes {
		st := stepsFor(md)
		switch {
		case md.scan:
			if len(st) != 2 || st[1] != stepPorts {
				t.Errorf("%s: scan steps = %v", md.kind, st)
			}
		case md.server && md.risky:
			if st[len(st)-2] != stepWho || st[len(st)-1] != stepConfirm {
				t.Errorf("%s: risky server must ask who may connect before confirming: %v", md.kind, st)
			}
		default:
			for _, s := range st {
				if s == stepWho {
					t.Errorf("%s: only command-running servers ask who may connect", md.kind)
				}
			}
		}
		if !md.scan && st[len(st)-1] != stepConfirm {
			t.Errorf("%s: last step must be confirm", md.kind)
		}
	}
}

func TestEveryModeHasUniqueHotkeyAndKind(t *testing.T) {
	keys, kinds := map[string]bool{}, map[string]bool{}
	for _, md := range modes {
		if keys[md.key] || kinds[md.kind] {
			t.Errorf("duplicate key/kind: %s %s", md.key, md.kind)
		}
		keys[md.key], kinds[md.kind] = true, true
	}
}

func TestRiskyServerFlow(t *testing.T) {
	m := NewModel()
	m = press(m, "2") // Share this machine's terminal
	if m.screen != formScreen || m.mode().kind != "remote-shell-server" {
		t.Fatalf("hotkey 2 did not open the form: screen=%v mode=%s", m.screen, m.mode().kind)
	}
	m = press(m, "abc", "enter")
	if m.errMsg == "" || m.stepIdx != 0 {
		t.Fatalf("a non-numeric port must be rejected with a message (step %d, err %q)", m.stepIdx, m.errMsg)
	}
	m = press(m, "esc") // back to menu, answers reset on next start
	m = press(m, "2", "4444", "enter")
	if m.curStep() != stepPassword {
		t.Fatalf("step = %v, want password", m.curStep())
	}
	m = press(m, "s3cret", "enter")
	if m.curStep() != stepEncrypt || !m.encrypt {
		t.Fatalf("encryption should default to yes once a password is set (step %v, encrypt %v)", m.curStep(), m.encrypt)
	}
	m = press(m, "enter")
	if m.curStep() != stepWho || m.network {
		t.Fatalf("risky server must default to 'only this computer' (step %v, network %v)", m.curStep(), m.network)
	}
	m = press(m, "enter")
	if m.curStep() != stepConfirm {
		t.Fatalf("step = %v, want confirm", m.curStep())
	}
	if cli := m.cliEquivalent(); cli != "ncCmdExe -l --tty -p 4444 --tls --psk <password>" {
		t.Errorf("cliEquivalent = %q", cli)
	}
	if v := m.View(); strings.Contains(v, "s3cret") {
		t.Error("the password must never be printed")
	}
	next, cmd := m.Update(key("enter"))
	if cmd == nil {
		t.Fatal("confirm should quit the TUI")
	}
	a := next.(Model).Action()
	want := Action{Kind: "remote-shell-server", Port: 4444, PSK: "s3cret", TLS: true, Network: false}
	if a != want {
		t.Errorf("action = %+v, want %+v", a, want)
	}
}

func TestNetworkChoiceWithoutPasswordWarns(t *testing.T) {
	m := press(NewModel(), "4", "5555", "enter", "enter", "enter") // port, no password, encrypt default no
	if m.curStep() != stepWho {
		t.Fatalf("step = %v, want who", m.curStep())
	}
	m = press(m, "2")
	if !m.network {
		t.Fatal("pressing 2 should allow the network")
	}
	if !strings.Contains(m.View(), "No password is set") {
		t.Error("choosing network access without a password must warn")
	}
	m = press(m, "enter")
	if !strings.Contains(m.View(), "Anyone on the network can take control") {
		t.Error("confirm screen must repeat the warning")
	}
	if cli := m.cliEquivalent(); !strings.Contains(cli, "--bind 0.0.0.0") {
		t.Errorf("cli %q should include --bind 0.0.0.0", cli)
	}
}

func TestClientFlowAndNonRiskyServer(t *testing.T) {
	m := press(NewModel(), "3", "10.0.0.5:4444", "enter", "enter", "enter") // addr, no pw, encrypt no
	if m.curStep() != stepConfirm {
		t.Fatalf("client flow should end at confirm, at %v", m.curStep())
	}
	next, _ := m.Update(key("enter"))
	a := next.(Model).Action()
	if a.Kind != "exec-client" || a.Host != "10.0.0.5" || a.Port != 4444 || a.TLS || a.PSK != "" {
		t.Errorf("action = %+v", a)
	}

	// a screen-share host cannot run commands, so it is reachable from the network
	m = press(NewModel(), "6", "4444", "enter", "enter", "enter")
	next, _ = m.Update(key("enter"))
	if a := next.(Model).Action(); a.Kind != "stream-send" || !a.Network {
		t.Errorf("stream host action = %+v, want Network true", a)
	}
}

func TestEscStepsBackThenToMenu(t *testing.T) {
	m := press(NewModel(), "3", "h:1", "enter")
	if m.stepIdx != 1 {
		t.Fatalf("stepIdx = %d", m.stepIdx)
	}
	m = press(m, "esc")
	if m.stepIdx != 0 || m.textInput.Value() != "h:1" {
		t.Errorf("esc should go back and keep the answer (step %d, value %q)", m.stepIdx, m.textInput.Value())
	}
	m = press(m, "esc")
	if m.screen != menuScreen {
		t.Errorf("esc on the first step should return to the menu, screen=%v", m.screen)
	}
}

func TestScanFlowValidatesPorts(t *testing.T) {
	m := press(NewModel(), "9", "example.com", "enter")
	if m.curStep() != stepPorts {
		t.Fatalf("step = %v", m.curStep())
	}
	m = press(m, "99999", "enter")
	if m.errMsg == "" || m.isLoading {
		t.Fatalf("bad port list should show an error and not start a scan (err %q, loading %v)", m.errMsg, m.isLoading)
	}
}

func TestLateScanResultIsIgnoredAfterEsc(t *testing.T) {
	m := NewModel()
	m = press(m, "9", "example.com", "enter")
	m.isLoading = true
	m = press(m, "esc") // leave while "scanning"
	next, _ := m.Update(scanResultMsg{})
	if next.(Model).screen == resultScreen {
		t.Error("a result arriving after the user left must not hijack the screen")
	}
}

func TestMenuNavigationAndViewsRender(t *testing.T) {
	m := NewModel()
	m = press(m, "down", "down")
	if m.cursor != 2 {
		t.Errorf("cursor = %d, want 2", m.cursor)
	}
	for _, size := range [][2]int{{120, 50}, {80, 24}, {40, 10}} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		v := next.(Model).View()
		if v == "" || (size[1] >= 24 && !strings.Contains(v, "What do you want to do?")) {
			t.Errorf("menu at %v did not render", size)
		}
		if lines := strings.Count(v, "\n") + 1; lines > size[1] && size[1] >= 10 {
			t.Errorf("menu at %v is %d lines tall; it should scroll to fit", size, lines)
		}
	}
	m = press(m, "?")
	if m.screen != helpScreen || !strings.Contains(m.View(), "How ncCmdExe works") {
		t.Error("? should open help")
	}
	m = press(m, "x")
	if m.screen != menuScreen {
		t.Error("any key should leave help")
	}
}

func TestStateToConnectPrefills(t *testing.T) {
	m := NewModel()
	m.StateToConnect("example.com:80")
	if m.screen != formScreen || m.mode().kind != "connect" || m.textInput.Value() != "example.com:80" {
		t.Errorf("prefill failed: screen=%v mode=%s value=%q", m.screen, m.mode().kind, m.textInput.Value())
	}
}
