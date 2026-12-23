package app

import (
	"bytes"
	"io"
	"os"
	"sync"
	"testing"

	"memo/internal/config"
	"memo/internal/logx"
)

// TestMain gives the whole package a throwaway data directory. Many tests
// here construct an App or an agent.Executor without choosing a data dir of
// their own, and config.DataDir() then resolved to the process-relative
// "data" — i.e. internal/app/data inside the source tree, which collected a
// machine.key, permission files and agent backups (and, before
// TestAgentWrappers_WithExecutor reset its own override, those tests
// silently shared whatever temp dir an earlier test had set instead). A test
// that sets MEMO_DATA_DIR itself and calls config.ResetForTests still gets
// its own directory; on cleanup it falls back to this one, not the tree.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "memo-app-test-data-")
	if err != nil {
		panic(err)
	}
	os.Setenv("MEMO_DATA_DIR", dir)
	config.ResetForTests()
	logx.SetOutput(io.MultiWriter(os.Stderr, testLog))
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// testLog keeps what is logged while a test reads along. It is set once, before
// the tests: exchanging the output of a logger in use is a data race.
var testLog = &logRecorder{}

type logRecorder struct {
	mu  sync.Mutex
	on  bool
	buf bytes.Buffer
}

func (r *logRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.on {
		r.buf.Write(p)
	}
	return len(p), nil
}

// recordLog keeps the log until the test ends; the returned func reads it.
func recordLog(t *testing.T) func() string {
	t.Helper()
	set := func(on bool) {
		testLog.mu.Lock()
		defer testLog.mu.Unlock()
		testLog.on = on
		testLog.buf.Reset()
	}
	set(true)
	t.Cleanup(func() { set(false) })
	return func() string {
		testLog.mu.Lock()
		defer testLog.mu.Unlock()
		return testLog.buf.String()
	}
}
