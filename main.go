// herdr-open sends a file from a remote machine to the computer you are sitting at and
// opens it there, over a unix socket that your SSH connection forwards (RemoteForward).
//
//	on your computer:   herdr-open serve        (or: herdr-open service install, macOS)
//	on the remote host: herdr-open send FILE...
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

var version = "dev" // set with -ldflags "-X main.version=..."

const usage = `herdr-open %s: open a remote file on the computer you are sitting at.

On your computer:
  herdr-open serve [--socket P] [--dir D] [--max-mb N] [--no-open]
  herdr-open service install|uninstall|status     (macOS launchd agent)
On the remote host:
  herdr-open send [--reveal|--save] [--pause] FILE...
  herdr-open doctor                               check the forwarded socket
Other:
  herdr-open context-cwd                          print the herdr plugin context's directory
  herdr-open version

The socket defaults to ~/.herdr-open/herdr-open.sock on both sides (HERDR_OPEN_SOCKET
overrides it). Files are saved under ~/Downloads/herdr-open/<remote host>/.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, usage, version)
		os.Exit(2)
	}
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "serve":
		err = runServe(args)
	case "send":
		err = runSend(args)
	case "doctor":
		err = runDoctor(args)
	case "service":
		err = runService(args)
	case "context-cwd":
		err = runContextCwd()
	case "version", "--version", "-V":
		fmt.Println(version)
	case "help", "--help", "-h":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n"+usage, cmd, version)
		os.Exit(2)
	}
	if err != nil {
		if !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stderr, "herdr-open:", err)
		}
		os.Exit(1)
	}
}

func newFlagSet(name string) *flag.FlagSet {
	return flag.NewFlagSet("herdr-open "+name, flag.ContinueOnError)
}

func defaultSocket() string {
	if s := os.Getenv("HERDR_OPEN_SOCKET"); s != "" {
		return s
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".herdr-open", "herdr-open.sock")
}

func defaultDownloadDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Downloads", "herdr-open")
}

// runContextCwd prints the directory a herdr plugin action was invoked from, so the
// plugin's shell scripts need no JSON tool.
func runContextCwd() error {
	var ctx struct {
		FocusedPaneCwd string `json:"focused_pane_cwd"`
		WorkspaceCwd   string `json:"workspace_cwd"`
	}
	if raw := os.Getenv("HERDR_PLUGIN_CONTEXT_JSON"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &ctx)
	}
	for _, dir := range []string{ctx.FocusedPaneCwd, ctx.WorkspaceCwd} {
		if dir != "" {
			fmt.Println(dir)
			return nil
		}
	}
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	fmt.Println(dir)
	return nil
}
