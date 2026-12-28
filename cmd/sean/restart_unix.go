//go:build !windows && !plan9

package main

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// dupListenerForExec duplicates the HTTP listener and clears close-on-exec so
// the replacement process can adopt the same socket. The returned file must
// stay open until syscall.Exec succeeds.
func dupListenerForExec(ln net.Listener) (*os.File, error) {
	tcp, ok := ln.(*net.TCPListener)
	if !ok {
		return nil, fmt.Errorf("listener is %T, cannot hand off", ln)
	}
	f, err := tcp.File()
	if err != nil {
		return nil, fmt.Errorf("duplicate listener: %w", err)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_SETFD, 0); errno != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("clear listener close-on-exec: %w", errno)
	}
	return f, nil
}

// execRestartProcess replaces the current process image with the same binary
// and environment, preserving the PID (important for container PID 1) and any
// inherited listener fd.
func execRestartProcess(env []string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("resolve executable: %w", err)
	}
	return syscall.Exec(exe, os.Args, env)
}
