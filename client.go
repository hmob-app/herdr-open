package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const dialTimeout = 5 * time.Second

// errNoServer explains the one setup mistake everyone makes first.
func errNoServer(socket string, err error) error {
	return fmt.Errorf(`cannot reach the herdr-open server through %s (%v).
The socket appears only while an SSH connection from your computer forwards it (ssh -R,
RemoteForward). Keep one connection per host for that alone, not a RemoteForward in
~/.ssh/config (see the README), for example:
  autossh -M 0 -N -o ExitOnForwardFailure=yes -R %s:<socket path on your computer> <this-host>
and "herdr-open serve" (or the launchd service) must be running there.
Run "herdr-open doctor" for details.`, socket, err, socket)
}

func dial(socket string) (net.Conn, error) {
	conn, err := net.DialTimeout("unix", socket, dialTimeout)
	if err != nil {
		return nil, errNoServer(socket, err)
	}
	return conn, nil
}

func readReply(conn net.Conn) (reply, error) {
	_ = conn.SetReadDeadline(time.Now().Add(idleTimeout))
	line, err := readLine(bufio.NewReader(conn), maxHeader)
	if err != nil {
		return reply{}, fmt.Errorf("no answer from the server: %w", err)
	}
	var rep reply
	if err := json.Unmarshal(line, &rep); err != nil {
		return reply{}, errors.New("malformed answer from the server")
	}
	return rep, nil
}

func ping(socket string) (reply, error) {
	conn, err := dial(socket)
	if err != nil {
		return reply{}, err
	}
	defer conn.Close()
	if err := writeJSONLine(conn, header{V: protocolVersion, Action: actionPing}); err != nil {
		return reply{}, err
	}
	return readReply(conn)
}

func sendFile(socket, path, action, host string) (reply, error) {
	return sendFileWithProgress(socket, path, action, host, nil)
}

func sendFileWithProgress(socket, path, action, host string, progressOut io.Writer) (reply, error) {
	f, err := os.Open(path)
	if err != nil {
		return reply{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return reply{}, err
	}
	if info.IsDir() {
		return reply{}, fmt.Errorf("%s is a directory; archive it first (tar czf x.tgz %s)", path, path)
	}
	if !info.Mode().IsRegular() {
		return reply{}, fmt.Errorf("%s is not a regular file", path)
	}
	conn, err := dial(socket)
	if err != nil {
		return reply{}, err
	}
	defer conn.Close()
	progress := newTransferProgress(progressOut, filepath.Base(path), info.Size())
	defer progress.clear()
	h := header{V: protocolVersion, Action: action, Name: filepath.Base(path), Size: info.Size(), Host: host}
	if err := writeJSONLine(conn, h); err != nil {
		return reply{}, err
	}
	var dst io.Writer = conn
	if progress != nil {
		dst = transferWriter{dst: conn, progress: progress}
	}
	written, err := io.CopyN(dst, f, info.Size())
	if err != nil {
		if errors.Is(err, io.EOF) {
			return reply{}, fmt.Errorf("%s changed while sending: sent %d of %d bytes", path, written, info.Size())
		}
		// The server may refuse (too large) and close before reading the body; its
		// reply says why, so prefer it over the write error.
		if rep, rerr := readReply(conn); rerr == nil && !rep.OK {
			return rep, nil
		}
		if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
			return reply{}, errors.New("the server closed the connection during the transfer")
		}
		return reply{}, err
	}
	// A fast reply needs no waiting line. If the reply takes longer than the
	// display delay, show it then; a late timer is harmless because clear marks
	// the progress done.
	var waitTimer *time.Timer
	if progress != nil {
		if progress.isVisible() {
			progress.sent()
		} else {
			waitTimer = time.AfterFunc(progress.waitDelay(), func() { progress.sent() })
		}
	}
	rep, err := readReply(conn)
	if waitTimer != nil {
		waitTimer.Stop()
	}
	return rep, err
}

func runSend(args []string) error {
	fs := newFlagSet("send")
	socket := fs.String("socket", defaultSocket(), "forwarded unix socket")
	reveal := fs.Bool("reveal", false, "show the file in the file manager instead of opening it")
	save := fs.Bool("save", false, "only save the file")
	host := fs.String("host", "", "host name to file it under (default: this machine's hostname)")
	pause := fs.Bool("pause", false, "wait for Enter before exiting (for file managers that clear the screen)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pause {
		defer waitForEnter()
	}
	if fs.NArg() == 0 {
		return errors.New("usage: herdr-open send [--reveal|--save] FILE...")
	}
	action := actionOpen
	if *reveal {
		action = actionReveal
	}
	if *save {
		action = actionSave
	}
	if *host == "" {
		*host, _ = os.Hostname()
	}
	failed := 0
	progressOut := terminalProgress(os.Stderr)
	for _, path := range fs.Args() {
		rep, err := sendFileWithProgress(*socket, path, action, *host, progressOut)
		switch {
		case err != nil:
			failed++
			fmt.Fprintf(os.Stderr, "%s: %v\n", path, err)
		case !rep.OK:
			failed++
			fmt.Fprintf(os.Stderr, "%s: refused: %s\n", path, rep.Error)
		default:
			fmt.Printf("%s: %s as %s\n", path, rep.Action, rep.Path)
			if rep.Note != "" {
				fmt.Printf("  %s\n", rep.Note)
			}
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %d files failed", failed, fs.NArg())
	}
	return nil
}

func runDoctor(args []string) error {
	fs := newFlagSet("doctor")
	socket := fs.String("socket", defaultSocket(), "forwarded unix socket")
	pause := fs.Bool("pause", false, "wait for Enter before exiting")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pause {
		defer waitForEnter()
	}
	fmt.Printf("herdr-open %s\nsocket: %s\n", version, *socket)
	info, err := os.Lstat(*socket)
	switch {
	case errors.Is(err, os.ErrNotExist):
		dir := filepath.Dir(*socket)
		if _, derr := os.Stat(dir); derr != nil {
			fmt.Printf("  directory %s is missing: create it (mkdir -m 700 %s), then reconnect SSH\n", dir, dir)
		}
		return errNoServer(*socket, err)
	case err != nil:
		return err
	case info.Mode()&os.ModeSocket == 0:
		return fmt.Errorf("%s exists but is not a socket", *socket)
	}
	rep, err := ping(*socket)
	if err != nil {
		fmt.Println("  the socket exists but nothing answers: a stale socket from an earlier SSH session")
		fmt.Println("  (set StreamLocalBindUnlink yes in this host's sshd_config), another ssh to this host")
		fmt.Println("  that carried the same RemoteForward took the socket over and exited (keep the forward")
		fmt.Println("  out of ~/.ssh/config), or the server is not running")
		return err
	}
	fmt.Printf("ok: server %s (herdr-open %s) answers\n", rep.Server, rep.Version)
	return nil
}

func waitForEnter() {
	fmt.Fprint(os.Stderr, "\nPress Enter to close.")
	_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
}
