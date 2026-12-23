package llama

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/logx"
)

// Which process may Memo stop?
//
// An engine whose Memo died abnormally (crash, kill -9, OOM) is not reaped by
// the OS (see sysproc_*.go), so it keeps its port and its memory. Memo used to
// clear such a leftover by killing WHATEVER listened on the port, which also
// ended a developer server or another app that happened to use 8081. Now every
// engine start writes down its process id (engine-<port>.pid in the data
// folder) and only a process on record, still running an engine binary, is ever
// stopped. A port held by anybody else is left alone and the engine moves to a
// free one.

// PortBusyError says that a port belongs to a program Memo did not start.
type PortBusyError struct {
	Port    int
	Program string // executable name, "" when it could not be read
}

func (e *PortBusyError) Error() string {
	name := e.Program
	if name == "" {
		name = "another program"
	}
	return fmt.Sprintf("port %d is used by %s, which Memo did not start", e.Port, name)
}

// engineRecordPath is the file that remembers which process was started for port.
func engineRecordPath(port int) string {
	return config.DataPath(fmt.Sprintf("engine-%d.pid", port))
}

// RecordEngine remembers that Memo started pid for port. port is the port the
// engine was asked to use, also when it had to move to another one, so the next
// start for that port finds the leftover wherever it listens.
func RecordEngine(port, pid int) {
	path := engineRecordPath(port)
	if err := os.WriteFile(path, []byte(strconv.Itoa(pid)+"\n"), 0o644); err != nil {
		logx.Printf("llama: could not write %s: %v", path, err)
	}
}

// ForgetEngine drops the record for port once pid has ended. A record that
// already names a newer process is left alone.
func ForgetEngine(port, pid int) {
	if recordedEngine(port) == pid {
		_ = os.Remove(engineRecordPath(port))
	}
}

func recordedEngine(port int) int {
	b, err := os.ReadFile(engineRecordPath(port))
	if err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

// StopRecordedEngine stops the engine Memo itself started for port, if it is
// still running, and reports whether it did. A process id that now belongs to
// another program (the ids are reused) is not touched.
func StopRecordedEngine(port int) bool {
	pid := recordedEngine(port)
	if pid <= 0 {
		return false
	}
	defer func() { _ = os.Remove(engineRecordPath(port)) }()
	if !isEngineProgram(processPath(pid)) {
		return false
	}
	logx.Printf("llama: stopping an engine left over from an earlier run (PID %d, port %d)", pid, port)
	if err := terminatePID(pid); err != nil {
		logx.Printf("llama: could not stop PID %d: %v", pid, err)
		return false
	}
	return true
}

// StopAllRecordedEngines stops every engine on record, whatever port it uses,
// and returns how many were still running (`memo --kill`).
func StopAllRecordedEngines() int {
	files, _ := filepath.Glob(config.DataPath("engine-*.pid"))
	stopped := 0
	for _, f := range files {
		name := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(f), "engine-"), ".pid")
		port, err := strconv.Atoi(name)
		if err != nil {
			continue
		}
		if StopRecordedEngine(port) {
			stopped++
		}
	}
	return stopped
}

// ClaimPort returns the port an engine should listen on: want, after stopping
// an engine of Memo's own that was left behind there, or a free port when
// another program holds want. That program is never touched.
func ClaimPort(want int) (int, error) {
	StopRecordedEngine(want)
	if portFree(want) {
		return want, nil
	}
	busy := &PortBusyError{Port: want, Program: programName(processPath(pidListeningOnPort(want)))}
	free, err := freePort()
	if err != nil {
		return 0, fmt.Errorf("%w, and no other port could be opened: %v", busy, err)
	}
	logx.Printf("llama: %v; using port %d instead", busy, free)
	return free, nil
}

// portFree reports whether an engine could listen on port. Connecting comes
// first: some systems let a second program bind 127.0.0.1 while another one
// already listens on every address.
func portFree(port int) bool {
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	if conn, err := net.DialTimeout("tcp", addr, 300*time.Millisecond); err == nil {
		_ = conn.Close()
		return false
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func freePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

// programName is the bare, lower-case executable name of a process path. It
// accepts both separators, whatever system it runs on.
func programName(path string) string {
	path = strings.ToLower(strings.TrimSpace(path))
	if i := strings.LastIndexAny(path, "/\\"); i >= 0 {
		path = path[i+1:]
	}
	return strings.TrimSuffix(path, ".exe")
}

// isEngineProgram reports whether path is one of the engines Memo starts.
func isEngineProgram(path string) bool {
	name := programName(path)
	for _, prefix := range []string{"llama-server", "rpc-server", "whisper-server"} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	return false
}

// isMemoProgram reports whether path is a Memo backend.
func isMemoProgram(path string) bool {
	name := programName(path)
	return name == "memo" || strings.HasPrefix(name, "memo-backend")
}

// parseNetstatListener finds the process listening on port in the output of
// Windows' `netstat -ano`. Only the local address counts, compared exactly: a
// browser CONNECTED to the port, or a listener on port 80810, is not its owner.
// The state column is translated on a localized Windows, so a listener is
// recognized by its foreign address, which has port 0.
func parseNetstatListener(out string, port int) int {
	suffix := fmt.Sprintf(":%d", port)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 || !strings.EqualFold(fields[0], "TCP") {
			continue
		}
		if !strings.HasSuffix(fields[1], suffix) || !strings.HasSuffix(fields[2], ":0") {
			continue
		}
		if pid, err := strconv.Atoi(fields[len(fields)-1]); err == nil && pid > 0 {
			return pid
		}
	}
	return 0
}
