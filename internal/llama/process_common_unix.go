//go:build !windows

package llama

import (
	"memo/internal/logx"
	"os"
	"os/exec"
	"syscall"
	"time"
)

func processSignalTerm(p *os.Process) error {
	return p.Signal(syscall.SIGTERM)
}

// hideConsole is only needed on Windows, where a console helper opens a window.
func hideConsole(*exec.Cmd) {}

func processIsAlive(p *os.Process) bool {
	return p.Signal(syscall.Signal(0)) == nil
}

func forceKillCmd(cmd *exec.Cmd, waitDone chan struct{}) {
	pid := cmd.Process.Pid
	pgid, err := syscall.Getpgid(pid)
	if err == nil && pgid != 0 {
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
	} else {
		_ = cmd.Process.Kill()
	}

	if waitDone != nil {
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			logx.Printf("llama: WARNING — process may not have exited cleanly")
		}
	}
}
