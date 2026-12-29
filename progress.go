package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

const (
	progressDelay        = 200 * time.Millisecond
	progressInterval     = 100 * time.Millisecond
	defaultProgressWidth = 60
	progressBarWidth     = 12
	progressNameWidth    = 24
)

// progressNow is replaceable in tests. Production uses the wall clock.
var progressNow = time.Now

// transferProgress draws one file's progress on a terminal. All methods are nil-safe,
// so a send without a terminal needs no progress branch. There is no rendering
// goroutine: writes are rendered from the copy loop and throttled by the clock.
type transferProgress struct {
	mu      sync.Mutex
	out     io.Writer
	name    string
	total   int64
	width   int
	written int64
	started time.Time
	last    time.Time
	visible bool
	done    bool
	now     func() time.Time
}

func newTransferProgress(out io.Writer, name string, total int64) *transferProgress {
	if out == nil {
		return nil
	}
	now := progressNow
	return &transferProgress{
		out: out, name: name, total: total, width: terminalWidth(out),
		started: now(), now: now,
	}
}

// transferWriter counts the bytes a socket write actually accepted, including a
// partial write that also returns an error. Progress is display-only: its writes
// never propagate an error into the transfer.
type transferWriter struct {
	dst      io.Writer
	progress *transferProgress
}

func (w transferWriter) Write(p []byte) (int, error) {
	n, err := w.dst.Write(p)
	if n > 0 {
		w.progress.add(int64(n))
	}
	return n, err
}

// add records bytes and renders at most ten times per second once the transfer has
// been running long enough to be worth showing.
func (p *transferProgress) add(n int64) {
	if p == nil || n <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.written += n
	if p.total <= 0 || p.written >= p.total {
		return
	}
	now := p.now()
	if now.Sub(p.started) < progressDelay {
		return
	}
	if !p.last.IsZero() && now.Sub(p.last) < progressInterval {
		return
	}
	p.refreshWidth()
	p.draw(progressLine(p.name, p.written, p.total, p.width))
	p.last = now
}

// sent replaces the bar with a waiting state until the server's reply arrives.
// The caller decides when it is worth showing: immediately once a bar is visible,
// or from a timer after the display delay for a fast transfer.
func (p *transferProgress) sent() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.refreshWidth()
	p.draw(waitingLine(p.name, p.total, p.width))
}

// clear removes the line if one was drawn and prevents a pending wait timer from
// drawing after the result has been printed.
func (p *transferProgress) clear() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.done {
		return
	}
	p.done = true
	p.clearLine()
}

// clearLine erases the current terminal row. It never moves the cursor to
// another row: after a resize a terminal may truncate or reflow old text, and
// moving up by a predicted row count could erase an earlier result.
func (p *transferProgress) clearLine() {
	if !p.visible {
		return
	}
	_, _ = fmt.Fprint(p.out, "\r\x1b[2K")
	p.visible = false
}

// isVisible reports whether a bar or waiting line is currently on screen.
func (p *transferProgress) isVisible() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.visible
}

// waitDelay is how long a fast transfer should wait before showing the
// server-reply state, so a quick reply does not flash a line.
func (p *transferProgress) waitDelay() time.Duration {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	remaining := progressDelay - p.now().Sub(p.started)
	if remaining < 0 {
		return 0
	}
	return remaining
}

func (p *transferProgress) refreshWidth() {
	p.width = terminalWidth(p.out)
}

// draw replaces the previous line. The caller holds p.mu.
func (p *transferProgress) draw(line string) {
	if p.out == nil || line == "" {
		return
	}
	p.refreshWidth()
	p.clearLine()
	_, _ = fmt.Fprintf(p.out, "\r%s", line)
	p.visible = true
}

// terminalProgress returns stderr when it is a terminal that can show an
// updating line, and nil for pipes, files, and dumb terminals.
func terminalProgress(f *os.File) io.Writer {
	if f == nil || os.Getenv("TERM") == "dumb" {
		return nil
	}
	if !term.IsTerminal(int(f.Fd())) {
		return nil
	}
	return f
}

// progressWidth is the terminal's column count minus one when COLUMNS is
// usable, otherwise a conservative default. It never returns a tiny width.
func progressWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n >= 20 && n <= 240 {
		return n - 1
	}
	return defaultProgressWidth
}

// terminalWidth asks the terminal itself first; COLUMNS is only a fallback for
// outputs that are not a terminal (as in tests).
func terminalWidth(out io.Writer) int {
	if f, ok := out.(*os.File); ok {
		if width, _, err := term.GetSize(int(f.Fd())); err == nil && width > 0 {
			return max(1, width-1)
		}
	}
	return progressWidth()
}

// progressLine renders a bar when it fits. The bar is dropped before the
// filename, which is truncated only as much as the remaining width requires.
func progressLine(name string, done, total int64, width int) string {
	if total <= 0 || width <= 0 {
		return ""
	}
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	pct := int(done * 100 / total)
	suffix := fmt.Sprintf(" %3d%% %s / %s", pct, formatBytes(done), formatBytes(total))
	filled := pct * progressBarWidth / 100
	bar := "[" + strings.Repeat("=", filled) + strings.Repeat(" ", progressBarWidth-filled) + "]"
	name = sanitizeProgressName(name)
	if cellWidth(bar)+cellWidth(suffix)+1 <= width {
		return fitLine(name, " "+bar+suffix, width)
	}
	return fitLine(name, suffix, width)
}

func waitingLine(name string, total int64, width int) string {
	return fitLine(sanitizeProgressName(name)+": ", formatBytes(total)+" sent, waiting for remote...", width)
}

// fitLine keeps suffix intact when possible and truncates name to the remaining
// cells. If suffix alone is too wide, it is truncated instead.
func fitLine(name, suffix string, width int) string {
	if width <= 0 {
		return ""
	}
	suffix = truncateCells(suffix, width)
	return truncateCells(name, width-cellWidth(suffix)) + suffix
}

// sanitizeProgressName removes terminal controls and invisible formatting
// characters, then caps the display width. The transfer itself keeps the
// original name.
func sanitizeProgressName(name string) string {
	name = strings.ToValidUTF8(name, "?")
	var b strings.Builder
	for _, r := range name {
		if unicode.IsControl(r) || invisible(r) {
			r = '?'
		}
		b.WriteRune(r)
	}
	return truncateCells(b.String(), progressNameWidth)
}

// cellWidth is the terminal-cell width of s.
func cellWidth(s string) int {
	return runewidth.StringWidth(s)
}

func truncateCells(s string, max int) string {
	if max <= 0 {
		return ""
	}
	return runewidth.Truncate(s, max, "")
}

func formatBytes(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	value := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB"} {
		value /= 1024
		if value < 1024 || unit == "TiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
	}
	return ""
}
