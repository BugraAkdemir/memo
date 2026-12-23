package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"memo/internal/bysystem"
	"memo/internal/replcli"
)

// startBackend starts a backend for a command that found none and returns the
// port to use. A Memo that came with the system has a service for that; without
// a session that knows it (a container, a rescue shell) it starts like any other.
func startBackend(port int) (int, error) {
	if !bysystem.Installed() {
		return port, spawnDetachedBackend(port)
	}
	if err := bysystem.StartService(); err == nil {
		return bysystem.Port(), nil
	}
	port = bysystem.FreePort()
	return port, spawnDetachedBackend(port)
}

// becomeWindow replaces this process with Memo's window, so that the desktop
// takes the program it started for the window it sees. A window that is already
// open comes to the front instead (frontend/linux/runner).
func becomeWindow() int {
	path, err := replcli.GUIPath()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	port := bysystem.Port()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	running := replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port)).Status(ctx) == nil
	cancel()
	if !running {
		if port, err = startBackend(port); err != nil {
			fmt.Fprintf(os.Stderr, "%v\n", err) // the window says what is missing
		}
	}
	if err := execProgram(path, append(os.Environ(), replcli.GUIBackendEnv(port))); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	return 0
}
