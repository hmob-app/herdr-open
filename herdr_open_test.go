package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSanitizeName(t *testing.T) {
	cases := map[string]string{
		"report.pdf":           "report.pdf",
		"../../etc/passwd":     "passwd",
		`..\..\win.ini`:        "win.ini",
		"/abs/path/x.txt":      "x.txt",
		".bashrc":              "_bashrc",
		"..":                   "file",
		".":                    "file",
		"":                     "file",
		"a\x00b\nc.txt":        "a_b_c.txt",
		"  spaced name.md  ":   "spaced name.md",
		"中文文件.md":              "中文文件.md",
		"bad\xffutf8.txt":      "bad_utf8.txt",
		"dir/":                 "dir",
		"...hidden":            "___hidden",
		"invoice\u202efdp.exe": "invoice_fdp.exe",
		"zero\u200bwidth.txt":  "zero_width.txt",
		"bidi\u2066x\u2069.md": "bidi_x_.md",
	}
	for in, want := range cases {
		if got := sanitizeName(in); got != want {
			t.Errorf("sanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("长", 100) + ".pdf" // 300 bytes of stem
	got := sanitizeName(long)
	if len(got) > maxNameBytes || !strings.HasSuffix(got, ".pdf") || !strings.HasPrefix(got, "长") {
		t.Errorf("long name not truncated cleanly: %d bytes %q", len(got), got)
	}
}

func TestSanitizeHost(t *testing.T) {
	cases := map[string]string{
		"build-box.example": "build-box.example",
		"../../x":           "x",
		"a b/c":             "abc",
		"":                  "remote",
		"..":                "remote",
		"主机":                "remote",
	}
	for in, want := range cases {
		if got := sanitizeHost(in); got != want {
			t.Errorf("sanitizeHost(%q) = %q, want %q", in, got, want)
		}
	}
	if got := sanitizeHost(strings.Repeat("h", 100)); len(got) != maxHostBytes {
		t.Errorf("host not capped: %d", len(got))
	}
}

func TestOpensSafely(t *testing.T) {
	for _, n := range []string{"a.pdf", "B.PNG", "c.md", "d.txt", "e.docx", "f.mov"} {
		if !opensSafely(n) {
			t.Errorf("%s should open", n)
		}
	}
	for _, n := range []string{"x.command", "Setup.pkg", "a.webloc", "run.sh", "i.mobileconfig",
		"s.py", "page.html", "img.svg", "a.zip", "noext", "x.app", "m.docm"} {
		if opensSafely(n) {
			t.Errorf("%s should only be revealed", n)
		}
	}
}

type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) open(action, path string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, action+" "+filepath.Base(path))
	return nil
}

// startServer runs a server on a socket in a short temp dir (unix socket paths are
// limited to ~104 bytes on macOS, and t.TempDir() can be long).
func startServer(t *testing.T, maxSize int64) (*server, *recorder) {
	t.Helper()
	base, err := os.MkdirTemp("", "ho")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	rec := &recorder{}
	s := &server{
		socket:  filepath.Join(base, "s", "sock"),
		dir:     filepath.Join(base, "dl"),
		maxSize: maxSize,
		opener:  rec.open,
		logf:    func(string, ...any) {},
	}
	ln, err := s.listen()
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = s.serve(ln); close(done) }()
	t.Cleanup(func() { ln.Close(); <-done })
	return s, rec
}

func writeFile(t *testing.T, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSendOpensAndSaves(t *testing.T) {
	s, rec := startServer(t, 1<<20)
	data := bytes.Repeat([]byte("herdr-open\n"), 5000)
	src := writeFile(t, "notes.md", data)

	rep, err := sendFile(s.socket, src, actionOpen, "box-1")
	if err != nil || !rep.OK {
		t.Fatalf("send: %v %+v", err, rep)
	}
	if rep.Action != "opened" {
		t.Errorf("action = %q", rep.Action)
	}
	want := filepath.Join(s.dir, "box-1", "notes.md")
	if rep.Path != want {
		t.Errorf("path = %q, want %q", rep.Path, want)
	}
	got, err := os.ReadFile(want)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("content mismatch (err %v)", err)
	}
	if info, _ := os.Stat(want); info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	if info, _ := os.Stat(filepath.Join(s.dir, "box-1")); info.Mode().Perm() != 0o700 {
		t.Errorf("dir mode = %v", info.Mode().Perm())
	}

	// Same name again: a new file, never an overwrite.
	rep2, err := sendFile(s.socket, src, actionSave, "box-1")
	if err != nil || !rep2.OK || rep2.Action != "saved" {
		t.Fatalf("second send: %v %+v", err, rep2)
	}
	if filepath.Base(rep2.Path) != "notes (1).md" {
		t.Errorf("second path = %q", rep2.Path)
	}
	if len(rec.calls) != 1 || rec.calls[0] != "open notes.md" {
		t.Errorf("opener calls = %v", rec.calls)
	}
	// No partial files left behind.
	entries, _ := os.ReadDir(filepath.Join(s.dir, "box-1"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".partial-") {
			t.Errorf("leftover %s", e.Name())
		}
	}
}

func TestRiskyFileIsRevealedNotOpened(t *testing.T) {
	s, rec := startServer(t, 1<<20)
	src := writeFile(t, "install.command", []byte("#!/bin/sh\necho hi\n"))
	rep, err := sendFile(s.socket, src, actionOpen, "h")
	if err != nil || !rep.OK {
		t.Fatalf("send: %v %+v", err, rep)
	}
	if rep.Action != "revealed" || rep.Note == "" {
		t.Errorf("reply = %+v", rep)
	}
	if len(rec.calls) != 1 || rec.calls[0] != "reveal install.command" {
		t.Errorf("opener calls = %v", rec.calls)
	}
}

func TestNoOpenOnlySaves(t *testing.T) {
	s, rec := startServer(t, 1<<20)
	s.noOpen = true
	rep, err := sendFile(s.socket, writeFile(t, "a.pdf", []byte("%PDF")), actionOpen, "h")
	if err != nil || !rep.OK || rep.Action != "saved" {
		t.Fatalf("send: %v %+v", err, rep)
	}
	if len(rec.calls) != 0 {
		t.Errorf("opener called: %v", rec.calls)
	}
}

func TestTooLargeIsRefused(t *testing.T) {
	s, _ := startServer(t, 1024)
	rep, err := sendFile(s.socket, writeFile(t, "big.bin", make([]byte, 4096)), actionOpen, "h")
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if rep.OK || !strings.Contains(rep.Error, "limit") {
		t.Errorf("reply = %+v", rep)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.dir, "h")); len(entries) != 0 {
		t.Errorf("files written for a refused transfer: %v", entries)
	}
}

func TestTruncatedTransferLeavesNothing(t *testing.T) {
	s, _ := startServer(t, 1<<20)
	conn, err := net.Dial("unix", s.socket)
	if err != nil {
		t.Fatal(err)
	}
	_ = writeJSONLine(conn, header{V: protocolVersion, Action: actionSave, Name: "cut.txt", Size: 100, Host: "h"})
	_, _ = conn.Write([]byte("only ten.."))
	conn.(*net.UnixConn).CloseWrite()
	rep, err := readReply(conn)
	conn.Close()
	if err != nil || rep.OK {
		t.Fatalf("reply = %+v, err %v", rep, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.dir, "h")); len(entries) != 0 {
		t.Errorf("leftovers: %v", entries)
	}
}

func TestBadHeaders(t *testing.T) {
	s, _ := startServer(t, 1<<20)
	for name, line := range map[string]string{
		"not json":    "hello\n",
		"old version": `{"v":0,"action":"open"}` + "\n",
		"bad action":  `{"v":1,"action":"exec","name":"x","size":1}` + "\n",
		"negative":    `{"v":1,"action":"save","name":"x","size":-1}` + "\n",
		"too long":    `{"v":1,"name":"` + strings.Repeat("a", maxHeader) + `"}` + "\n",
	} {
		conn, err := net.Dial("unix", s.socket)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = conn.Write([]byte(line))
		rep, err := readReply(conn)
		conn.Close()
		if err != nil || rep.OK || rep.Error == "" {
			t.Errorf("%s: reply = %+v, err %v", name, rep, err)
		}
	}
}

func TestPing(t *testing.T) {
	s, _ := startServer(t, 1<<20)
	rep, err := ping(s.socket)
	if err != nil || !rep.OK || rep.Action != "pong" || rep.Version != version {
		t.Fatalf("ping: %+v %v", rep, err)
	}
}

func TestSocketPermissionsAndStaleSocket(t *testing.T) {
	s, _ := startServer(t, 1<<20)
	info, err := os.Stat(s.socket)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("socket mode = %v", info.Mode().Perm())
	}
	if d, _ := os.Stat(filepath.Dir(s.socket)); d.Mode().Perm() != 0o700 {
		t.Errorf("socket dir mode = %v", d.Mode().Perm())
	}
	// A second server on a live socket must refuse.
	s2 := *s
	if _, err := s2.listen(); err == nil || !strings.Contains(err.Error(), "already listening") {
		t.Errorf("second listen: %v", err)
	}

	// A stale socket file (nobody listening) is replaced.
	base, _ := os.MkdirTemp("", "ho")
	defer os.RemoveAll(base)
	stale := filepath.Join(base, "sock")
	ln, err := net.Listen("unix", stale)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false)
	ln.Close()
	s3 := &server{socket: stale, dir: base, maxSize: 1, logf: func(string, ...any) {}}
	ln3, err := s3.listen()
	if err != nil {
		t.Fatalf("listen over stale socket: %v", err)
	}
	ln3.Close()
}

func TestSendWithoutServerExplainsSetup(t *testing.T) {
	_, err := sendFile(filepath.Join(t.TempDir(), "none.sock"), writeFile(t, "a.txt", []byte("x")), actionOpen, "h")
	if err == nil || !strings.Contains(err.Error(), "RemoteForward") {
		t.Errorf("err = %v", err)
	}
}

func TestSendRejectsDirectory(t *testing.T) {
	s, _ := startServer(t, 1<<20)
	if _, err := sendFile(s.socket, t.TempDir(), actionOpen, "h"); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("err = %v", err)
	}
}

func TestReadLineLimit(t *testing.T) {
	r := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 100)+"\n"), 16)
	if _, err := readLine(r, 50); err != errHeaderTooLong {
		t.Errorf("err = %v", err)
	}
	r = bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 40)+"\nrest"), 16)
	line, err := readLine(r, 50)
	if err != nil || len(line) != 41 {
		t.Errorf("line %d err %v", len(line), err)
	}
}

func TestContextCwd(t *testing.T) {
	t.Setenv("HERDR_PLUGIN_CONTEXT_JSON", `{"focused_pane_cwd":"/srv/repo","workspace_cwd":"/srv"}`)
	out := captureStdout(t, func() { _ = runContextCwd() })
	if out != "/srv/repo\n" {
		t.Errorf("got %q", out)
	}
	t.Setenv("HERDR_PLUGIN_CONTEXT_JSON", `{"workspace_cwd":"/srv"}`)
	if out := captureStdout(t, func() { _ = runContextCwd() }); out != "/srv\n" {
		t.Errorf("got %q", out)
	}
}

func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	r, w, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = w
	f()
	w.Close()
	os.Stdout = old
	var b bytes.Buffer
	_, _ = b.ReadFrom(r)
	return b.String()
}
