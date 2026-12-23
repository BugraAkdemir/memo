package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// "memo help" never mentioned memo mcp or memo notes.
func TestPrintHelp_NamesEveryCommand(t *testing.T) {
	help := captureStdout(t, func() { printHelp("1.2.3") })
	for name := range subcommandDispatch {
		if strings.HasPrefix(name, "-") {
			continue
		}
		if !strings.Contains(help, "memo "+name) {
			t.Errorf("memo help does not mention %q", "memo "+name)
		}
	}
}

func TestUnknownCommand_SuggestsAndFails(t *testing.T) {
	for words, want := range map[string]string{
		"provder list": "memo provider",
		"staus":        "memo status",
		"modle":        "memo model",
		"serv":         "memo service",
		"PROVIDER":     "memo provider",
	} {
		code := 0
		out := captureStderr(t, func() { code = unknownCommand(strings.Fields(words), subcommandDispatch) })
		if code != 2 || !strings.Contains(out, "did you mean: "+want+"\n") {
			t.Errorf("memo %s: exit %d, output %q, want the suggestion %q", words, code, out, want)
		}
	}
	out := captureStderr(t, func() { unknownCommand([]string{"what is the weather"}, subcommandDispatch) })
	if strings.Contains(out, "did you mean") || !strings.Contains(out, `memo -p "what is the weather"`) {
		t.Errorf("a question: output %q", out)
	}
	out = captureStderr(t, func() { unknownCommand([]string{"status"}, subcommandDispatch) })
	if !strings.Contains(out, "write the command first") {
		t.Errorf("a command after a flag: output %q", out)
	}
}

// startPrintBackend answers one "memo -p" with the given stream and records
// the message it got.
func startPrintBackend(t *testing.T, sse ...string) (port int, message *string) {
	t.Helper()
	message = new(string)
	reply := func(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }
	mux := http.NewServeMux()
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"status": "ok"}) })
	mux.HandleFunc("/api/agent/chat", func(w http.ResponseWriter, r *http.Request) { reply(w, map[string]string{"id": "c1"}) })
	mux.HandleFunc("/api/send/stream", func(w http.ResponseWriter, r *http.Request) {
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		*message, _ = body["message"].(string)
		for _, line := range sse {
			fmt.Fprint(w, "data: "+line+"\n\n")
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err = strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port, message
}

// withStdin runs fn with f as the command's standard input.
func withStdin(t *testing.T, f *os.File, fn func()) {
	t.Helper()
	old := os.Stdin
	os.Stdin = f
	defer func() { os.Stdin = old }()
	fn()
}

func devNull(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

// A cron job went on as if all was well after an answer that never came.
func TestRunPrintMode_ExitCodeTellsWhetherAnAnswerCame(t *testing.T) {
	cases := []struct {
		name string
		sse  []string
		want int
	}{
		{"an answer", []string{`{"content":"hello"}`, `{"content":"9","finish_reason":"memory_used"}`, `{"content":"","done":true,"finish_reason":"stop"}`}, 0},
		{"an error in the stream", []string{`{"error":"no model loaded","done":true}`}, 1},
		{"half an answer", []string{`{"content":"hel"}`, `{"error":"connection lost","done":true}`}, 1},
		{"nothing at all", []string{`{"content":"","done":true,"finish_reason":"stop"}`}, 1},
	}
	for _, c := range cases {
		port, _ := startPrintBackend(t, c.sse...)
		code := -1
		out := captureStdout(t, func() {
			withStdin(t, devNull(t), func() { code = runPrintMode(port, "hi", "", false) })
		})
		if code != c.want {
			t.Errorf("%s: exit code %d, want %d", c.name, code, c.want)
		}
		if !strings.Contains(out, "[chat:c1]") {
			t.Errorf("%s: the chat to go on with is missing: %q", c.name, out)
		}
		if c.want == 0 && !strings.HasPrefix(out, "hello\n") {
			t.Errorf("%s: output %q, want only the words of the answer first", c.name, out)
		}
	}
}

// A script opens the path it is given. A picture drawn in Incognito has none.
func TestRunPrintMode_PictureIsAPathOrAnError(t *testing.T) {
	cases := []struct {
		name, content, answer string
		want                  int
	}{
		{"a saved picture", "/data/generated-images/cat.png", "/data/generated-images/cat.png\n", 0},
		{"a picture drawn in Incognito", "incognito-5b1c.png", "\n", 1},
	}
	for _, c := range cases {
		port, _ := startPrintBackend(t, `{"content":"`+c.content+`","finish_reason":"generated_image"}`, `{"content":"","done":true,"finish_reason":"stop"}`)
		code := -1
		out := captureStdout(t, func() {
			withStdin(t, devNull(t), func() { code = runPrintMode(port, "draw a cat", "", false) })
		})
		if code != c.want || !strings.HasPrefix(out, c.answer+"[chat:") {
			t.Errorf("%s: exit code %d and output %q, want %d and %q first", c.name, code, out, c.want, c.answer)
		}
	}
}

func TestRunPrintMode_AddsRedirectedText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notlar.txt")
	if err := os.WriteFile(path, []byte("süt al\nekmek al\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()

	port, message := startPrintBackend(t, `{"content":"ok","done":true,"finish_reason":"stop"}`)
	captureStdout(t, func() {
		withStdin(t, f, func() { runPrintMode(port, "özetle", "", false) })
	})
	if want := "özetle\n\nsüt al\nekmek al"; *message != want {
		t.Errorf("message = %q, want %q", *message, want)
	}
}

func TestReadPipedText(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	start := time.Now()
	if got, err := readPipedText(r, 50*time.Millisecond); got != "" || err != nil || time.Since(start) > 5*time.Second {
		t.Errorf("a pipe nobody writes to: %q, %v after %v", got, err, time.Since(start))
	}

	r2, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r2.Close()
	go func() {
		_, _ = io.WriteString(w2, "from another command")
		w2.Close()
	}()
	if got, err := readPipedText(r2, 5*time.Second); got != "from another command" || err != nil {
		t.Errorf("a pipe: %q, %v", got, err)
	}

	if got, err := readPipedText(devNull(t), time.Second); got != "" || err != nil {
		t.Errorf("/dev/null: %q, %v", got, err)
	}
}
