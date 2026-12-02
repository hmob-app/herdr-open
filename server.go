package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	headerTimeout = 10 * time.Second
	idleTimeout   = 60 * time.Second
	maxConcurrent = 4
)

type server struct {
	socket  string
	dir     string // base download directory; files go to dir/<host>/
	maxSize int64
	noOpen  bool                            // save only, whatever the client asks
	opener  func(action, path string) error // nil: use the platform opener
	logf    func(format string, args ...any)
}

// listen creates the socket's directory (0700) and the socket (0600). A stale socket
// left by a crashed server is removed; a live one is an error.
func (s *server) listen() (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(s.socket), 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(filepath.Dir(s.socket), 0o700); err != nil {
		return nil, err
	}
	if _, err := os.Lstat(s.socket); err == nil {
		if c, err := net.DialTimeout("unix", s.socket, time.Second); err == nil {
			c.Close()
			return nil, fmt.Errorf("another server is already listening on %s", s.socket)
		}
		if err := os.Remove(s.socket); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("unix", s.socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(s.socket, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

func (s *server) serve(ln net.Listener) error {
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			defer conn.Close()
			s.handle(conn)
		}()
	}
}

func (s *server) handle(conn net.Conn) {
	r := bufio.NewReaderSize(conn, 64*1024)
	_ = conn.SetDeadline(time.Now().Add(headerTimeout))
	line, err := readLine(r, maxHeader)
	if err != nil {
		s.fail(conn, fmt.Sprintf("reading header: %v", err))
		return
	}
	var h header
	if err := json.Unmarshal(line, &h); err != nil {
		s.fail(conn, "malformed header")
		return
	}
	if h.V != protocolVersion {
		s.fail(conn, fmt.Sprintf("unsupported protocol version %d (server speaks %d)", h.V, protocolVersion))
		return
	}
	switch h.Action {
	case actionPing:
		host, _ := os.Hostname()
		_ = writeJSONLine(conn, reply{OK: true, Action: "pong", Server: host, Version: version})
		return
	case actionOpen, actionReveal, actionSave:
	default:
		s.fail(conn, fmt.Sprintf("unknown action %q", h.Action))
		return
	}
	if h.Size < 0 || h.Size > s.maxSize {
		s.fail(conn, fmt.Sprintf("file is %d bytes; the limit is %d", h.Size, s.maxSize))
		return
	}

	host := sanitizeHost(h.Host)
	name := sanitizeName(h.Name)
	dir := filepath.Join(s.dir, host)
	path, err := receive(dir, name, &deadlineReader{conn: conn, r: r}, h.Size)
	if err != nil {
		s.fail(conn, err.Error())
		return
	}
	markQuarantined(path)

	action, note := h.Action, ""
	if s.noOpen {
		action = actionSave
	}
	if action == actionOpen && !opensSafely(name) {
		action, note = actionReveal, "not opened: only documents, images and media open directly; shown in the file manager instead"
	}
	done := "saved"
	if action != actionSave {
		open := s.opener
		if open == nil {
			open = platformOpen
		}
		if err := open(action, path); err != nil {
			note = fmt.Sprintf("saved, but %s failed: %v", action, err)
		} else if action == actionOpen {
			done = "opened"
		} else {
			done = "revealed"
		}
	}
	s.logf("%s %s (%d bytes) from %s", done, path, h.Size, host)
	_ = conn.SetDeadline(time.Now().Add(headerTimeout))
	_ = writeJSONLine(conn, reply{OK: true, Action: done, Path: path, Note: note})
}

// receive writes exactly size bytes from src to a 0600 temporary file in dir (created
// 0700), then links it to a free name derived from name. Nothing is left behind on error.
func receive(dir, name string, src io.Reader, size int64) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".partial-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return "", err
	}
	n, err := io.Copy(tmp, io.LimitReader(src, size))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && n != size {
		err = fmt.Errorf("connection closed after %d of %d bytes", n, size)
	}
	if err != nil {
		return "", err
	}
	return uniquePath(tmp.Name(), dir, name)
}

func (s *server) fail(conn net.Conn, msg string) {
	s.logf("refused: %s", msg)
	_ = conn.SetDeadline(time.Now().Add(headerTimeout))
	_ = writeJSONLine(conn, reply{OK: false, Error: msg})
}

// deadlineReader extends the connection deadline on every read, so a slow but moving
// transfer is fine and a stalled one ends after idleTimeout.
type deadlineReader struct {
	conn net.Conn
	r    io.Reader
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	_ = d.conn.SetDeadline(time.Now().Add(idleTimeout))
	return d.r.Read(p)
}

func runServe(args []string) error {
	fs := newFlagSet("serve")
	socket := fs.String("socket", defaultSocket(), "unix socket to listen on")
	dir := fs.String("dir", defaultDownloadDir(), "directory to save files in (one subdirectory per remote host)")
	maxMB := fs.Int64("max-mb", 512, "largest file accepted, in MiB")
	noOpen := fs.Bool("no-open", false, "only save files, never open or reveal them")
	if err := fs.Parse(args); err != nil {
		return err
	}
	logger := log.New(os.Stderr, "herdr-open: ", log.LstdFlags)
	s := &server{socket: *socket, dir: *dir, maxSize: *maxMB << 20, noOpen: *noOpen, logf: logger.Printf}
	ln, err := s.listen()
	if err != nil {
		return err
	}
	logger.Printf("version %s listening on %s, saving to %s", version, s.socket, s.dir)
	return s.serve(ln)
}
