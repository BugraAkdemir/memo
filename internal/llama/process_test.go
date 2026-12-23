//go:build !windows

package llama

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess_ListenOnPort is not a real test — it's a re-exec target
// (classic os/exec-testing pattern) that startListener
// spawns as a separate process to stand in for a program that uses a port:
// binds an ephemeral port, prints it, and blocks, so the parent test has a
// real OS-level listener with its own PID to kill.
func TestHelperProcess_ListenOnPort(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Println("LISTEN_FAILED")
		os.Exit(1)
	}
	defer l.Close()
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	time.Sleep(30 * time.Second)
}

// startListener runs the helper above from an executable called name, so the
// process looks like that program to the rest of the system. It returns the
// running command and the port it listens on.
func startListener(t *testing.T, name string) (*exec.Cmd, int) {
	t.Helper()
	if runtime.GOOS != "linux" {
		if _, err := exec.LookPath("lsof"); err != nil {
			t.Skip("lsof is not available in this environment")
		}
	}
	bin := filepath.Join(t.TempDir(), name)
	src, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	dst, err := os.OpenFile(bin, os.O_CREATE|os.O_WRONLY, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		t.Fatal(err)
	}
	if err := dst.Close(); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "-test.run=^TestHelperProcess_ListenOnPort$")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe() error = %v", err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("failed to start helper process: %v", err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("failed to read helper's port: %v", err)
	}
	line = strings.TrimSpace(line)
	if line == "LISTEN_FAILED" {
		t.Fatal("helper process failed to bind a port")
	}
	port, err := strconv.Atoi(line)
	if err != nil {
		t.Fatalf("unexpected helper output %q: %v", line, err)
	}
	// Give the OS a moment to make the listener visible to lsof.
	time.Sleep(200 * time.Millisecond)
	return cmd, port
}

// exitedWithin reports whether cmd ended. This test is the helper's direct
// parent, so a killed-but-unreaped child is a zombie that signal(0) still calls
// alive; Wait only returns once the process has really exited.
func exitedWithin(cmd *exec.Cmd, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

// A llama-server orphaned by an earlier Memo that died abnormally keeps its
// port (see the Pdeathsig note in Start). It is on record, so the next start for
// that port stops it and gets the port back.
func TestClaimPort_StopsMemosOwnLeftover(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "llama-server")
	RecordEngine(port, cmd.Process.Pid)

	// Reap the child while ClaimPort waits for it to end.
	exited := make(chan bool, 1)
	go func() { exited <- exitedWithin(cmd, 10*time.Second) }()

	got, err := ClaimPort(port)
	if err != nil {
		t.Fatalf("ClaimPort(%d) error = %v", port, err)
	}
	if !<-exited {
		t.Fatalf("the leftover engine (PID %d) is still running", cmd.Process.Pid)
	}
	if got != port {
		t.Errorf("ClaimPort(%d) = %d, want the same port once the leftover is gone", port, got)
	}
	if pid := recordedEngine(port); pid != 0 {
		t.Errorf("the record still names PID %d", pid)
	}
}

// The bug this file exists for: a developer server on 8081 was terminated
// because Memo wanted the port. It must survive, and the engine moves.
func TestClaimPort_NeverStopsAnotherProgram(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "devserver")

	got, err := ClaimPort(port)
	if err != nil {
		t.Fatalf("ClaimPort(%d) error = %v", port, err)
	}
	if got == port || got <= 0 {
		t.Errorf("ClaimPort(%d) = %d, want another free port", port, got)
	}
	if exitedWithin(cmd, 300*time.Millisecond) {
		t.Fatal("the other program was stopped")
	}
}

// The person's own llama-server is not Memo's either: only the record decides.
func TestClaimPort_LeavesAForeignLlamaServerAlone(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "llama-server")

	if got, err := ClaimPort(port); err != nil || got == port {
		t.Errorf("ClaimPort(%d) = %d, %v, want another port", port, got, err)
	}
	if exitedWithin(cmd, 300*time.Millisecond) {
		t.Fatal("a llama-server Memo did not start was stopped")
	}
}

// Process ids are reused: a stale record must not end whoever has the id now.
func TestStopRecordedEngine_IgnoresAReusedProcessID(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "editor")
	RecordEngine(port, cmd.Process.Pid)

	if StopRecordedEngine(port) {
		t.Error("StopRecordedEngine reported that it stopped an engine")
	}
	if exitedWithin(cmd, 300*time.Millisecond) {
		t.Fatal("a program that reused the process id was stopped")
	}
	if pid := recordedEngine(port); pid != 0 {
		t.Errorf("the stale record is still there (PID %d)", pid)
	}
}

func TestKillByPort_NamesTheOtherProgramAndLeavesIt(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "devserver")

	err := KillByPort(port)
	var busy *PortBusyError
	if !errors.As(err, &busy) {
		t.Fatalf("KillByPort(%d) = %v, want a *PortBusyError", port, err)
	}
	if busy.Port != port || busy.Program != "devserver" {
		t.Errorf("PortBusyError = %+v, want port %d and program devserver", busy, port)
	}
	if exitedWithin(cmd, 300*time.Millisecond) {
		t.Fatal("the other program was stopped")
	}
}

func TestKillByPort_StopsARecordedEngine(t *testing.T) {
	useTempDataDir(t)
	cmd, port := startListener(t, "whisper-server")
	RecordEngine(port, cmd.Process.Pid)

	exited := make(chan bool, 1)
	go func() { exited <- exitedWithin(cmd, 10*time.Second) }()
	if err := KillByPort(port); err != nil {
		t.Fatalf("KillByPort(%d) error = %v", port, err)
	}
	if !<-exited {
		t.Fatal("the recorded engine is still running")
	}
}
