//go:build windows

package llama

import (
	"fmt"
	"memo/internal/logx"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

func processSignalTerm(p *os.Process) error {
	// Windows has no SIGTERM; Kill is the only reliable signal.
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
			logx.Printf("llama: WARNING — process may not have exited cleanly")
		}
	}
}

// processPath returns pid's image name (tasklist gives no folder), "" when the
// process is gone.
func processPath(pid int) string {
	if pid <= 0 {
		return ""
	}
	cmd := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/NH", "/FO", "CSV")
	cmd.SysProcAttr = hiddenWindow()
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	// "llama-server.exe","1234","Console","1","12,345 K" — or a translated
	// "no tasks are running" sentence, which has no quotes.
	line := strings.TrimSpace(string(out))
	if !strings.HasPrefix(line, "\"") {
		return ""
	}
	name, _, _ := strings.Cut(line[1:], "\"")
	return name
}

func pidListeningOnPort(port int) int {
	cmd := exec.Command("netstat", "-ano")
	cmd.SysProcAttr = hiddenWindow()
	out, err := cmd.Output()
	if err != nil {
		logx.Printf("llama: netstat failed: %v", err)
		return 0
	}
	return parseNetstatListener(string(out), port)
}

// hiddenWindow keeps a console helper from flashing a window over the app.
func hiddenWindow() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
