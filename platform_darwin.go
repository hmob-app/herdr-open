package main

import (
	"fmt"
	"os/exec"
	"time"
)

func platformOpen(action, path string) error {
	args := []string{path}
	if action == actionReveal {
		args = []string{"-R", path}
	}
	return exec.Command("/usr/bin/open", args...).Run()
}

// markQuarantined sets the quarantine attribute browsers set on downloads, so Gatekeeper
// asks before anything in the file runs. Best effort: a failure leaves the file usable.
func markQuarantined(path string) {
	value := fmt.Sprintf("0081;%08x;herdr-open;", time.Now().Unix())
	_ = exec.Command("/usr/bin/xattr", "-w", "com.apple.quarantine", value, path).Run()
}
