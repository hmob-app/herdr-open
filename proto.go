package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The wire protocol, one connection per request:
//
//	client -> server: one JSON header line, then exactly Size bytes of file content
//	server -> client: one JSON reply line
//
// The header is capped at maxHeader bytes so a client cannot make the server buffer an
// unbounded line.
const (
	protocolVersion = 1
	maxHeader       = 8 * 1024
	maxNameBytes    = 200
	maxHostBytes    = 64
)

// Actions a client can ask for.
const (
	actionOpen   = "open"   // save, then open with the default app
	actionReveal = "reveal" // save, then show it in the file manager
	actionSave   = "save"   // save only
	actionPing   = "ping"   // no file: check that the server answers
)

type header struct {
	V      int    `json:"v"`
	Action string `json:"action"`
	Name   string `json:"name,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Host   string `json:"host,omitempty"`
}

type reply struct {
	OK      bool   `json:"ok"`
	Action  string `json:"action,omitempty"` // what was done: opened, revealed, saved, pong
	Path    string `json:"path,omitempty"`
	Note    string `json:"note,omitempty"`
	Error   string `json:"error,omitempty"`
	Server  string `json:"server,omitempty"` // server hostname, on ping
	Version string `json:"version,omitempty"`
}

var errHeaderTooLong = errors.New("header line too long")

// readLine reads one '\n'-terminated line of at most limit bytes.
func readLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		chunk, err := r.ReadSlice('\n')
		line = append(line, chunk...)
		if len(line) > limit {
			return nil, errHeaderTooLong
		}
		if err == nil {
			return line, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return nil, err
	}
}

func writeJSONLine(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

// sanitizeName turns a name sent by the remote side into a safe single path component.
// It never returns a path separator, a leading dot, a control character, or "".
func sanitizeName(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = filepath.Base(name)
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == utf8.RuneError, r == '/', r == 0, unicode.IsControl(r), invisible(r):
			b.WriteRune('_')
		default:
			b.WriteRune(r)
		}
	}
	name = strings.TrimSpace(b.String())
	// No hidden files and no "." / "..": a leading dot becomes an underscore.
	dots := len(name) - len(strings.TrimLeft(name, "."))
	name = strings.Repeat("_", dots) + name[dots:]
	if strings.Trim(name, "_") == "" {
		name = "file"
	}
	return truncateUTF8(name, maxNameBytes)
}

// invisible reports format and separator characters that change how a name displays
// without being seen, such as U+202E (right-to-left override, which can make
// "invoice\u202Efdp.exe" read as "invoiceexe.pdf") and U+200B (zero-width space).
func invisible(r rune) bool {
	return unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp, unicode.Co, unicode.Cs)
}

// sanitizeHost keeps [A-Za-z0-9._-], at most maxHostBytes, with no leading dot.
func sanitizeHost(host string) string {
	var b strings.Builder
	for _, r := range host {
		if r < utf8.RuneSelf && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-') {
			b.WriteRune(r)
		}
	}
	host = strings.TrimLeft(b.String(), ".")
	if len(host) > maxHostBytes {
		host = host[:maxHostBytes]
	}
	if host == "" {
		host = "remote"
	}
	return host
}

// truncateUTF8 cuts s to at most n bytes without splitting a character, keeping the
// extension when there is a short one.
func truncateUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	ext := filepath.Ext(s)
	if len(ext) > 16 {
		ext = ""
	}
	stem := s[:len(s)-len(ext)]
	limit := n - len(ext)
	for limit > 0 && !utf8.RuneStart(stem[limit]) {
		limit--
	}
	return stem[:limit] + ext
}

// safeToOpen lists the file types opened directly: documents, images and media whose
// default macOS apps display them without running code from the file. Anything else
// (scripts, installers, archives, HTML, SVG, source code, unknown types) is revealed in
// the file manager instead: a list of dangerous types is never complete, this one fails
// safe. Python files, for example, may open in Python Launcher, which runs them.
var safeToOpen = map[string]bool{
	".pdf": true, ".txt": true, ".md": true, ".markdown": true, ".log": true,
	".csv": true, ".tsv": true, ".json": true, ".yaml": true, ".yml": true, ".toml": true,
	".diff": true, ".patch": true, ".rtf": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".heic": true,
	".tif": true, ".tiff": true, ".bmp": true,
	".mp4": true, ".mov": true, ".m4v": true, ".mp3": true, ".m4a": true, ".wav": true,
	".aac": true, ".flac": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".pages": true, ".numbers": true, ".key": true,
}

func opensSafely(name string) bool {
	return safeToOpen[strings.ToLower(filepath.Ext(name))]
}

// uniquePath links tmp into dir under name, adding " (n)" before the extension until the
// name is free. Linking never overwrites, so two concurrent saves cannot clobber each other.
func uniquePath(tmp, dir, name string) (string, error) {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i < 1000; i++ {
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		path := filepath.Join(dir, candidate)
		err := os.Link(tmp, path)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for %q in %s", name, dir)
}
