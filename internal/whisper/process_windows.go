//go:build windows

package whisper

import (
	"fmt"
	"memo/internal/logx"
	"os"
	"os/exec"
	"strings"
	"time"
)

func processSignalTerm(p *os.Process) error {
	return p.Kill()
}

func processIsAlive(p *os.Process) bool {
	out, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", p.Pid), "/NH", "/FO", "CSV").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(out), fmt.Sprintf("%d", p.Pid))
}

func forceKillCmd(cmd *exec.Cmd, waitDone chan struct{}) {
	_ = cmd.Process.Kill()

	if waitDone != nil {
		select {
		case <-waitDone:
		case <-time.After(3 * time.Second):
			logx.Printf("whisper: WARNING — process may not have exited cleanly")
		}
	}
}
