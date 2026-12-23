//go:build windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

// detachAttr starts the spawned backend in its own process group so it
// survives this process exiting and doesn't receive a Ctrl+C/Ctrl+Break
// meant for this console.
func detachAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// execProgram runs the program at path; Windows cannot replace a process.
func execProgram(path string, args, env []string) error {
	cmd := exec.Command(path, args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = env, os.Stdout, os.Stderr
	return cmd.Run()
}
