package core

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/term"
)

// lineReader reads one line of REPL input, showing prompt first.
type lineReader interface {
	ReadLine(prompt string) (string, error)
}

// newLineReader returns an editing reader (cursor keys, history, Tab
// completion) on a terminal and a plain buffered reader otherwise, so piped
// input keeps working.
func newLineReader() lineReader {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return &plainReader{r: bufio.NewReader(os.Stdin)}
	}
	t := term.NewTerminal(stdio{}, "")
	t.AutoCompleteCallback = func(line string, pos int, key rune) (string, int, bool) {
		if key != '\t' {
			return line, pos, false
		}
		return completeLine(line, pos)
	}
	return &termReader{fd: fd, t: t}
}

type stdio struct{}

func (stdio) Read(p []byte) (int, error)  { return os.Stdin.Read(p) }
func (stdio) Write(p []byte) (int, error) { return os.Stdout.Write(p) }

// termReader puts the terminal in raw mode only while a line is being typed,
// so Ctrl+C still interrupts running commands the usual way.
type termReader struct {
	fd int
	t  *term.Terminal
}

func (r *termReader) ReadLine(prompt string) (string, error) {
	old, err := term.MakeRaw(r.fd)
	if err != nil { // cannot edit; degrade to a plain read
		fmt.Print(prompt)
		line, rerr := bufio.NewReader(os.Stdin).ReadString('\n')
		return strings.TrimRight(line, "\r\n"), rerr
	}
	defer term.Restore(r.fd, old) //nolint:errcheck
	r.t.SetPrompt(prompt)
	return r.t.ReadLine()
}

type plainReader struct{ r *bufio.Reader }

func (p *plainReader) ReadLine(prompt string) (string, error) {
	fmt.Print(prompt)
	line, err := p.r.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

var builtinCommands = []string{"!download", "!exit", "!help", "!quit", "!upload"}

// completeLine implements Tab completion for the REPL: built-in command names,
// and local paths after !upload. It reports ok=false when nothing changes.
func completeLine(line string, pos int) (string, int, bool) {
	if pos > len(line) {
		pos = len(line)
	}
	head, tail := line[:pos], line[pos:]

	if strings.HasPrefix(head, "!") && !strings.ContainsAny(head, " \t") {
		return replaceWord(head, tail, 0, matchPrefix(builtinCommands, head), true)
	}
	if rest, ok := strings.CutPrefix(head, "!upload "); ok {
		start := len(head) - len(rest)
		return replaceWord(head, tail, start, listPaths(rest), false)
	}
	return line, pos, false
}

// replaceWord swaps head[start:] for the longest common prefix of cands. A
// single non-directory candidate is finished with a trailing space.
func replaceWord(head, tail string, start int, cands []string, space bool) (string, int, bool) {
	if len(cands) == 0 {
		return head + tail, len(head), false
	}
	word := commonPrefix(cands)
	if len(cands) == 1 && space {
		word += " "
	}
	if word == head[start:] {
		return head + tail, len(head), false
	}
	newHead := head[:start] + word
	return newHead + tail, len(newHead), true
}

func matchPrefix(all []string, prefix string) []string {
	var out []string
	for _, s := range all {
		if strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return out
}

// listPaths returns the entries that complete a partial local path. Directories
// get a trailing separator so completion can continue into them.
func listPaths(partial string) []string {
	dir, base := filepath.Split(partial)
	readDir := dir
	if readDir == "" {
		readDir = "."
	}
	if strings.HasPrefix(readDir, "~") {
		if home, err := os.UserHomeDir(); err == nil {
			readDir = filepath.Join(home, readDir[1:])
		}
	}
	entries, err := os.ReadDir(readDir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, base) || (strings.HasPrefix(name, ".") && !strings.HasPrefix(base, ".")) {
			continue
		}
		full := dir + name
		if e.IsDir() {
			full += string(os.PathSeparator)
		}
		out = append(out, full)
	}
	sort.Strings(out)
	return out
}

func commonPrefix(ss []string) string {
	p := ss[0]
	for _, s := range ss[1:] {
		for !strings.HasPrefix(s, p) {
			p = p[:len(p)-1]
		}
	}
	return p
}

var _ io.ReadWriter = stdio{}
