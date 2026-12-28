//go:build windows

package main

import (
	"fmt"
	"net"
	"os"
	"os/exec"
)

// dupListenerForExec is a no-op on Windows: the child starts after the parent
// closes its listener and re-binds the configured address.
func dupListenerForExec(ln net.Listener) (*os.File, error) { return nil, nil }

// execRestartProcess starts a fresh copy of the executable and exits the old
// process. A short reconnect gap is possible on Windows (no fd handoff).
func execRestartProcess(env []string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	cmd := exec.Command(exe, os.Args[1:]...)
	cmd.Env = env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start replacement process: %w", err)
	}
	os.Exit(0)
	return nil
}
