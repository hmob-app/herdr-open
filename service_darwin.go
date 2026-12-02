package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

const serviceLabel = "io.github.hmob-app.herdr-open"

func plistPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "LaunchAgents", serviceLabel+".plist")
}

func logPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Library", "Logs", "herdr-open.log")
}

func xmlEscape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

func renderPlist(exe string, serveArgs []string) string {
	var args bytes.Buffer
	for _, a := range append([]string{exe, "serve"}, serveArgs...) {
		fmt.Fprintf(&args, "    <string>%s</string>\n", xmlEscape(a))
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>%s</string>
  <key>ProgramArguments</key>
  <array>
%s  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardErrorPath</key>
  <string>%s</string>
  <key>StandardOutPath</key>
  <string>%s</string>
</dict>
</plist>
`, serviceLabel, args.String(), xmlEscape(logPath()), xmlEscape(logPath()))
}

func launchctl(args ...string) error {
	out, err := exec.Command("/bin/launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %v: %v: %s", args, err, bytes.TrimSpace(out))
	}
	return nil
}

func runService(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: herdr-open service install [serve flags...] | uninstall | status")
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	target := domain + "/" + serviceLabel
	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil {
			return err
		}
		plist := plistPath()
		if err := os.MkdirAll(filepath.Dir(plist), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(plist, []byte(renderPlist(exe, args[1:])), 0o644); err != nil {
			return err
		}
		_ = launchctl("bootout", target) // reinstall: replace a running agent
		if err := launchctl("bootstrap", domain, plist); err != nil {
			return err
		}
		fmt.Printf("installed %s\n  runs: %s serve %v\n  log: %s\n", plist, exe, args[1:], logPath())
		return nil
	case "uninstall":
		_ = launchctl("bootout", target)
		if err := os.Remove(plistPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		fmt.Println("uninstalled", serviceLabel)
		return nil
	case "status":
		out, err := exec.Command("/bin/launchctl", "print", target).CombinedOutput()
		if err != nil {
			return fmt.Errorf("%s is not loaded", serviceLabel)
		}
		os.Stdout.Write(out)
		rep, err := ping(defaultSocket())
		if err != nil {
			return err
		}
		fmt.Printf("ping: ok (%s, herdr-open %s)\n", rep.Server, rep.Version)
		return nil
	}
	return fmt.Errorf("unknown service command %q", args[0])
}
