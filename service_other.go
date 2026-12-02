//go:build !darwin

package main

import "errors"

func runService([]string) error {
	return errors.New(`"service" manages a macOS launchd agent; elsewhere run "herdr-open serve" under your own supervisor (e.g. a systemd user unit)`)
}
