//go:build !darwin

package main

import (
	"os/exec"
	"path/filepath"
)

func platformOpen(action, path string) error {
	target := path
	if action == actionReveal {
		target = filepath.Dir(path)
	}
	return exec.Command("xdg-open", target).Run()
}

func markQuarantined(string) {}
