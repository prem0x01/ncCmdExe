package core

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompleteBuiltins(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"!up", "!upload ", true},
		{"!d", "!download ", true},
		{"!e", "!exit ", true},
		{"!", "", false}, // ambiguous, nothing common beyond "!"
		{"!h", "!help ", true},
		{"!upload ", "!upload ", false}, // empty dir listing handled by path branch
		{"ls", "ls", false},
	}
	for _, tc := range cases {
		got, pos, ok := completeLine(tc.in, len(tc.in))
		if tc.want == "" {
			if ok {
				t.Errorf("%q: unexpected completion %q", tc.in, got)
			}
			continue
		}
		if ok != tc.ok {
			t.Errorf("%q: ok=%v want %v", tc.in, ok, tc.ok)
		}
		if ok && (got != tc.want || pos != len(tc.want)) {
			t.Errorf("%q -> %q (pos %d), want %q", tc.in, got, pos, tc.want)
		}
	}
}

func TestCompletePaths(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"report.txt", "report.pdf", "notes.md", ".hidden"} {
		os.WriteFile(filepath.Join(dir, n), nil, 0o600) //nolint:errcheck
	}
	os.Mkdir(filepath.Join(dir, "photos"), 0o700) //nolint:errcheck
	p := func(s string) string { return "!upload " + filepath.Join(dir, s) }

	if got, _, ok := completeLine(p("no"), len(p("no"))); !ok || got != p("notes.md") {
		t.Errorf("single file: %q %v", got, ok)
	}
	if got, _, ok := completeLine(p("rep"), len(p("rep"))); !ok || got != p("report.") {
		t.Errorf("common prefix: %q %v", got, ok)
	}
	if got, _, ok := completeLine(p("ph"), len(p("ph"))); !ok || got != p("photos")+string(os.PathSeparator) {
		t.Errorf("directory gets separator: %q %v", got, ok)
	}
	if got, _, ok := completeLine(p(""), len(p(""))); ok && strings.Contains(got, ".hidden") {
		t.Errorf("dotfiles must stay hidden: %q", got)
	}
	if _, _, ok := completeLine(p("zzz"), len(p("zzz"))); ok {
		t.Error("no match must not change the line")
	}
}

func TestCompleteKeepsTail(t *testing.T) {
	got, pos, ok := completeLine("!up --flag", 3)
	if !ok || got != "!upload  --flag" || pos != len("!upload ") {
		t.Errorf("got %q pos %d ok %v", got, pos, ok)
	}
}

func TestPlainReader(t *testing.T) {
	r := &plainReader{r: bufioReader("one\ntwo")}
	for _, want := range []string{"one", "two"} {
		got, err := r.ReadLine("")
		if err != nil || got != want {
			t.Fatalf("got %q, %v want %q", got, err, want)
		}
	}
	if _, err := r.ReadLine(""); err == nil {
		t.Fatal("expected EOF")
	}
}

func bufioReader(s string) *bufio.Reader { return bufio.NewReader(strings.NewReader(s)) }
