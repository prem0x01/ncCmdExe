package core

import (
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"
)

// progress renders a one-line transfer meter on stderr. It is silent unless
// stderr is a terminal, so piped output and tests stay clean.
type progress struct {
	label string
	total uint64
	done  uint64
	start time.Time
	last  time.Time
	on    bool
}

func newProgress(label string, total uint64) *progress {
	return &progress{
		label: label,
		total: total,
		start: time.Now(),
		on:    term.IsTerminal(int(os.Stderr.Fd())),
	}
}

// add records n more bytes and redraws at most ten times a second.
func (p *progress) add(n int) {
	p.done += uint64(n)
	if !p.on || time.Since(p.last) < 100*time.Millisecond {
		return
	}
	p.last = time.Now()
	p.draw()
}

func (p *progress) draw() {
	pct := 100.0
	if p.total > 0 {
		pct = float64(p.done) * 100 / float64(p.total)
	}
	fmt.Fprintf(os.Stderr, "\r\033[K%s %5.1f%%  %s / %s  %s/s",
		p.label, pct, humanBytes(p.done), humanBytes(p.total), humanBytes(p.rate()))
}

func (p *progress) rate() uint64 {
	s := time.Since(p.start).Seconds()
	if s <= 0 {
		return 0
	}
	return uint64(float64(p.done) / s)
}

// finish draws the final state and ends the line.
func (p *progress) finish() {
	if !p.on {
		return
	}
	p.draw()
	fmt.Fprintln(os.Stderr)
}

// abort clears the meter line without a final state.
func (p *progress) abort() {
	if p.on {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
}

// writer wraps w so every successful write advances the meter.
func (p *progress) writer(w io.Writer) io.Writer { return progressWriter{w, p} }

type progressWriter struct {
	w io.Writer
	p *progress
}

func (pw progressWriter) Write(b []byte) (int, error) {
	n, err := pw.w.Write(b)
	pw.p.add(n)
	return n, err
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}
