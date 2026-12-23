package llama

import (
	"net"
	"os"
	"testing"

	"memo/internal/config"
)

// useTempDataDir gives the test its own data folder, where the engine records live.
func useTempDataDir(t *testing.T) {
	t.Helper()
	t.Setenv("MEMO_DATA_DIR", t.TempDir())
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
}

func TestIsEngineProgram(t *testing.T) {
	cases := map[string]bool{
		"/opt/memo/binaries/linux/cpu/llama-server":       true,
		"/Applications/Memo.app/x/llama-server-arm64":     true,
		`C:\Program Files\Memo\binaries\llama-server.exe`: true,
		"whisper-server.exe":                              true,
		"rpc-server":                                      true,
		"/usr/bin/node":                                   false,
		"/usr/bin/tail":                                   false,
		"/home/me/llama-server-logs/viewer":               false,
		"":                                                false,
	}
	for path, want := range cases {
		if got := isEngineProgram(path); got != want {
			t.Errorf("isEngineProgram(%q) = %v, want %v", path, got, want)
		}
	}
}

func TestParseNetstatListener(t *testing.T) {
	const out = "\r\nActive Connections\r\n\r\n" +
		"  Proto  Local Address          Foreign Address        State           PID\r\n" +
		"  TCP    127.0.0.1:52110        127.0.0.1:8081         ESTABLISHED     111\r\n" + // a browser connected to it
		"  TCP    0.0.0.0:80810          0.0.0.0:0              LISTENING       222\r\n" +
		"  TCP    127.0.0.1:8081         127.0.0.1:52110        ESTABLISHED     333\r\n" +
		"  TCP    [::1]:8082             [::]:0                 ABHÖREN         444\r\n" +
		"  TCP    127.0.0.1:8081         0.0.0.0:0              LISTENING       555\r\n" +
		"  UDP    0.0.0.0:8083           *:*                                    666\r\n"
	for port, want := range map[int]int{8081: 555, 8082: 444, 80810: 222, 8083: 0, 9999: 0} {
		if got := parseNetstatListener(out, port); got != want {
			t.Errorf("parseNetstatListener(port %d) = %d, want %d", port, got, want)
		}
	}
}

func TestProcessPath_OwnProcess(t *testing.T) {
	if got := processPath(os.Getpid()); got == "" {
		t.Error("processPath of this very process is empty")
	}
	if got := processPath(0); got != "" {
		t.Errorf("processPath(0) = %q, want empty", got)
	}
}

func TestPortFree(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	if portFree(port) {
		t.Errorf("portFree(%d) = true while somebody listens on it", port)
	}
	ln.Close()
	if !portFree(port) {
		t.Errorf("portFree(%d) = false after the listener was closed", port)
	}
}

func TestEngineRecord_OnlyForgottenByItsOwnProcess(t *testing.T) {
	useTempDataDir(t)
	RecordEngine(18081, 4242)
	ForgetEngine(18081, 1) // an older process that ends late
	if got := recordedEngine(18081); got != 4242 {
		t.Fatalf("recordedEngine = %d, want 4242", got)
	}
	ForgetEngine(18081, 4242)
	if got := recordedEngine(18081); got != 0 {
		t.Errorf("recordedEngine = %d after it was forgotten, want 0", got)
	}
}
