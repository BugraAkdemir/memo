package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"memo/internal/bysystem"
	"memo/internal/localkey"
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

// localKeyFile is where this backend writes the key to its address, "" when it asks
// for none. A Memo that came with the system asks for one however it was started:
// by its service, by hand, or for a terminal where there is no such service.
func localKeyFile() string {
	if bysystem.Installed() {
		return localkey.File()
	}
	return os.Getenv(localkey.EnvFile)
}

// runGUICommand is `memo gui [--chat ID]`. A desktop with its own way to talk to
// Memo opens the chat it wrote in with that.
func runGUICommand(args []string) int {
	fs := flag.NewFlagSet("gui", flag.ContinueOnError)
	chat := fs.String("chat", "", "The chat to show, instead of a new one")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	silenceLogs()
	return runGUI(*chat)
}

// guiArguments is what the window is started with to show chat
// (frontend/lib/core/desktop_link.dart).
func guiArguments(chat string) []string {
	if chat == "" {
		return nil
	}
	return []string{"--chat=" + chat}
}

var runWindow = execProgram // replaced in tests

// becomeWindow replaces this process with Memo's window, so that the desktop
// takes the program it started for the window it sees. A window that is already
// open comes to the front instead and shows chat (frontend/linux/runner).
func becomeWindow(chat string) int {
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
	if err := runWindow(path, guiArguments(chat), append(os.Environ(), replcli.GUIBackendEnv(port))); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		return 1
	}
	return 0
}
