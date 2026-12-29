package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProgressLineFormatting(t *testing.T) {
	line := progressLine("report.pdf", 47, 100, 80)
	for _, want := range []string{"report.pdf", "47%", "47 B", "100 B"} {
		if !strings.Contains(line, want) {
			t.Errorf("progress line %q lacks %q", line, want)
		}
	}
	if got := cellWidth(line); got > 80 {
		t.Errorf("line is %d cells wide: %q", got, line)
	}
	if line := progressLine("report.pdf", 150, 100, 80); !strings.Contains(line, "100%") {
		t.Errorf("over-reported progress was not clamped: %q", line)
	}
	if line := progressLine("empty", 0, 0, 80); line != "" {
		t.Errorf("empty file rendered a line: %q", line)
	}
}

func TestProgressLineNarrowOmitsBar(t *testing.T) {
	line := progressLine("a-long-file-name.bin", 50, 100, 20)
	if strings.Contains(line, "[") {
		t.Errorf("narrow line kept the bar: %q", line)
	}
	if got := cellWidth(line); got > 20 {
		t.Errorf("line is %d cells wide: %q", got, line)
	}
}

func TestSanitizeProgressName(t *testing.T) {
	cases := map[string]string{
		"plain.pdf":           "plain.pdf",
		"a\x1b[31m\n\x00.pdf": "a?[31m??.pdf",
		"bad\xffutf8":         "bad?utf8",
		"bidi\u202ename":      "bidi?name",
	}
	for in, want := range cases {
		if got := sanitizeProgressName(in); got != want {
			t.Errorf("sanitizeProgressName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitizeProgressName(strings.Repeat("长", 100)); cellWidth(got) > 24 {
		t.Errorf("long name was not capped: %d cells", cellWidth(got))
	}
}

func TestProgressThrottleAndWaiting(t *testing.T) {
	var out bytes.Buffer
	p := newTransferProgress(&out, "a.bin", 100)
	now := time.Unix(0, 0)
	p.now = func() time.Time { return now }
	p.started = now

	p.add(10) // before the display delay: no flash
	if out.Len() != 0 {
		t.Fatalf("early progress: %q", out.String())
	}
	now = now.Add(200 * time.Millisecond)
	p.add(10)
	if !strings.Contains(out.String(), "20%") {
		t.Fatalf("first visible update = %q", out.String())
	}
	out.Reset()
	now = now.Add(50 * time.Millisecond)
	p.add(10)
	if out.Len() != 0 {
		t.Fatalf("update inside throttle interval: %q", out.String())
	}
	now = now.Add(50 * time.Millisecond)
	p.add(10)
	if out.Len() == 0 {
		t.Fatal("update after throttle interval was not rendered")
	}

	out.Reset()
	now = now.Add(time.Second)
	p.add(60)
	p.sent()
	if !strings.Contains(out.String(), "sent, waiting for remote") {
		t.Fatalf("waiting state = %q", out.String())
	}
	p.clear()
	if !strings.HasSuffix(out.String(), "\x1b[2K") {
		t.Fatalf("clear did not return the cursor to the line start: %q", out.String())
	}
}

func TestFastTransferShowsOnlyWaiting(t *testing.T) {
	var out bytes.Buffer
	p := newTransferProgress(&out, "small.txt", 10)
	now := time.Unix(0, 0)
	p.now = func() time.Time { return now }
	p.started = now
	p.add(10)
	p.sent()
	if strings.Contains(out.String(), "[") {
		t.Fatalf("fast transfer drew a bar: %q", out.String())
	}
	if !strings.Contains(out.String(), "sent, waiting for remote") {
		t.Fatalf("fast transfer did not show the reply wait: %q", out.String())
	}
	p.clear()
}

func TestWaitDelay(t *testing.T) {
	p := newTransferProgress(io.Discard, "a.bin", 10)
	now := time.Unix(0, 0)
	p.now = func() time.Time { return now }
	p.started = now
	if got := p.waitDelay(); got != progressDelay {
		t.Fatalf("initial waitDelay = %v", got)
	}
	now = now.Add(100 * time.Millisecond)
	if got := p.waitDelay(); got != 100*time.Millisecond {
		t.Fatalf("remaining waitDelay = %v", got)
	}
	now = now.Add(200 * time.Millisecond)
	if got := p.waitDelay(); got != 0 {
		t.Fatalf("elapsed waitDelay = %v", got)
	}
}

func TestSentAfterClearIsIgnored(t *testing.T) {
	var out bytes.Buffer
	p := newTransferProgress(&out, "a.bin", 10)
	p.sent()
	p.clear()
	out.Reset()
	p.sent()
	if out.Len() != 0 {
		t.Fatalf("late timer drew after clear: %q", out.String())
	}
}

func TestEmptyWaitingLine(t *testing.T) {
	var out bytes.Buffer
	p := newTransferProgress(&out, "empty.txt", 0)
	p.sent()
	if !strings.Contains(out.String(), "0 B sent, waiting for remote") {
		t.Fatalf("empty waiting line = %q", out.String())
	}
	p.clear()
}

func TestRedrawAfterShrinkClearsOnlyCurrentRow(t *testing.T) {
	t.Setenv("COLUMNS", "20")
	var out bytes.Buffer
	p := newTransferProgress(&out, "a.bin", 100)
	p.visible = true
	p.draw("new")
	if got := out.String(); got != "\r\x1b[2K\rnew" {
		t.Fatalf("redraw touched another row: %q", got)
	}
}

func TestClearAfterShrinkStaysOnCurrentRow(t *testing.T) {
	t.Setenv("COLUMNS", "20")
	var out bytes.Buffer
	p := newTransferProgress(&out, "a.bin", 100)
	p.visible = true
	p.clear()
	if got := out.String(); got != "\r\x1b[2K" {
		t.Fatalf("clear touched another row: %q", got)
	}
}

type partialErrWriter struct {
	n   int
	err error
}

func (w partialErrWriter) Write([]byte) (int, error) { return w.n, w.err }

func TestTransferWriterCountsBytesWrittenBeforeError(t *testing.T) {
	boom := errors.New("socket failed")
	p := newTransferProgress(io.Discard, "a.bin", 10)
	w := transferWriter{dst: partialErrWriter{n: 3, err: boom}, progress: p}
	n, err := w.Write([]byte("abcdefghij"))
	if n != 3 || !errors.Is(err, boom) {
		t.Fatalf("Write = (%d, %v), want (3, boom)", n, err)
	}
	if p.written != 3 {
		t.Fatalf("progress counted %d bytes, want 3", p.written)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("display closed") }

func fakeProgressClock(t *testing.T) {
	t.Helper()
	t.Setenv("COLUMNS", "80")
	old := progressNow
	base := time.Unix(0, 0)
	ticks := 0
	progressNow = func() time.Time {
		ticks++
		return base.Add(time.Duration(ticks) * 250 * time.Millisecond)
	}
	t.Cleanup(func() { progressNow = old })
}

func TestSendProgressIntegration(t *testing.T) {
	fakeProgressClock(t)
	s, _ := startServer(t, 1<<20)
	data := bytes.Repeat([]byte("herdr-open\n"), 10000)
	src := writeFile(t, "notes.md", data)
	var progress bytes.Buffer

	rep, err := sendFileWithProgress(s.socket, src, actionOpen, "box-1", &progress)
	if err != nil || !rep.OK {
		t.Fatalf("send: %v %+v", err, rep)
	}
	got, err := os.ReadFile(rep.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved content mismatch (err %v)", err)
	}
	if !strings.Contains(progress.String(), "sent, waiting for remote") {
		t.Fatalf("progress lacks waiting state: %q", progress.String())
	}
	if !strings.HasSuffix(progress.String(), "\x1b[2K") {
		t.Fatalf("progress was not cleared: %q", progress.String())
	}
}

type notifyBuffer struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	notify chan struct{}
}

func (b *notifyBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	n, err := b.buf.Write(p)
	b.mu.Unlock()
	select {
	case b.notify <- struct{}{}:
	default:
	}
	return n, err
}

func (b *notifyBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForText(t *testing.T, b *notifyBuffer, text string) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		if strings.Contains(b.String(), text) {
			return
		}
		select {
		case <-b.notify:
		case <-deadline:
			t.Fatalf("timed out waiting for %q in %q", text, b.String())
		}
	}
}

// startReplyGateServer receives the declared file, then holds the reply until
// release is closed. It lets the test observe the waiting state.
func startReplyGateServer(t *testing.T) (socket string, received <-chan struct{}, release func()) {
	t.Helper()
	base, err := os.MkdirTemp("", "ho")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	socket = filepath.Join(base, "s")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan struct{})
	unblock := make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(unblock) }) }
	t.Cleanup(release)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		line, err := readLine(r, maxHeader)
		if err != nil {
			return
		}
		var h header
		if json.Unmarshal(line, &h) != nil {
			return
		}
		_, _ = io.CopyN(io.Discard, r, h.Size)
		close(got)
		<-unblock
		_ = writeJSONLine(conn, reply{OK: true, Action: "saved", Path: "/tmp/received"})
	}()
	return socket, got, release
}

func TestSendShowsWaitingUntilReply(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{name: "non-empty", data: []byte("small but slow to reply")},
		{name: "empty", data: nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket, received, release := startReplyGateServer(t)
			src := writeFile(t, "small.txt", tc.data)
			progress := &notifyBuffer{notify: make(chan struct{}, 1)}
			type result struct {
				rep reply
				err error
			}
			done := make(chan result, 1)
			go func() {
				rep, err := sendFileWithProgress(socket, src, actionSave, "h", progress)
				done <- result{rep: rep, err: err}
			}()

			select {
			case <-received:
			case <-time.After(2 * time.Second):
				t.Fatal("server did not receive the file")
			}
			waitForText(t, progress, "sent, waiting for remote")
			select {
			case res := <-done:
				t.Fatalf("send finished before the reply was released: %+v", res)
			default:
			}
			release()
			select {
			case res := <-done:
				if res.err != nil || !res.rep.OK {
					t.Fatalf("send: %v %+v", res.err, res.rep)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("send did not finish after the reply")
			}
			if !strings.HasSuffix(progress.String(), "\x1b[2K") {
				t.Fatalf("progress was not cleared after the reply: %q", progress.String())
			}
		})
	}
}

func TestProgressOutputFailureDoesNotFailTransfer(t *testing.T) {
	fakeProgressClock(t)
	s, _ := startServer(t, 1<<20)
	data := bytes.Repeat([]byte("x"), 4096)
	src := writeFile(t, "a.bin", data)

	rep, err := sendFileWithProgress(s.socket, src, actionSave, "h", failingWriter{})
	if err != nil || !rep.OK {
		t.Fatalf("send with broken progress output: %v %+v", err, rep)
	}
	got, err := os.ReadFile(rep.Path)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("saved content mismatch (err %v)", err)
	}
}

func TestRunSendNonTTYKeepsOutput(t *testing.T) {
	fakeProgressClock(t)
	s, _ := startServer(t, 1<<20)
	src := writeFile(t, "notes.md", []byte("hello"))
	oldOut, oldErr := os.Stdout, os.Stderr
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = outW, errW
	t.Cleanup(func() { os.Stdout, os.Stderr = oldOut, oldErr })

	sendErr := runSend([]string{"--socket", s.socket, "--save", src})
	_ = outW.Close()
	_ = errW.Close()
	os.Stdout, os.Stderr = oldOut, oldErr
	stdout, _ := io.ReadAll(outR)
	stderr, _ := io.ReadAll(errR)
	_ = outR.Close()
	_ = errR.Close()

	if sendErr != nil {
		t.Fatalf("runSend: %v", sendErr)
	}
	if len(stderr) != 0 {
		t.Fatalf("redirected stderr got %q", stderr)
	}
	if !strings.Contains(string(stdout), ": saved as ") {
		t.Fatalf("stdout changed: %q", stdout)
	}
}

func TestTerminalProgress(t *testing.T) {
	if terminalProgress(nil) != nil {
		t.Error("nil file enabled progress")
	}
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if terminalProgress(f) != nil {
		t.Error("regular file enabled progress")
	}
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	t.Setenv("TERM", "xterm")
	if terminalProgress(devNull) != nil {
		t.Error("character device that is not a terminal enabled progress")
	}
	t.Setenv("TERM", "dumb")
	if terminalProgress(devNull) != nil {
		t.Error("TERM=dumb enabled progress")
	}
}

func TestProgressWidth(t *testing.T) {
	t.Setenv("COLUMNS", "100")
	if got := progressWidth(); got != 99 {
		t.Errorf("progressWidth() = %d, want 99", got)
	}
	t.Setenv("COLUMNS", "10")
	if got := progressWidth(); got != defaultProgressWidth {
		t.Errorf("progressWidth() = %d, want default %d", got, defaultProgressWidth)
	}
}

func TestSanitizeProgressNamePath(t *testing.T) {
	// The caller passes a base name, but keep the function safe if that changes.
	if got := sanitizeProgressName(filepath.Base("dir/file.txt")); got != "file.txt" {
		t.Errorf("base name = %q", got)
	}
}
