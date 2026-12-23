package replcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func mustArgs(tt *testing.T, v any) json.RawMessage {
	tt.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		tt.Fatal(err)
	}
	return raw
}

// The question used to stop after 120 bytes, so the end of a long command was
// approved unseen.
func TestRun_PermissionRequest_ShowsTheWholeCommand(tt *testing.T) {
	command := "cd /srv/proje && echo " + strings.Repeat("güvenli-görünen-iş ", 30) + "; rm -rf ~/önemli-klasör"
	event := string(mustArgs(tt, map[string]any{
		"type": "permission_request", "request_id": "req-9", "tool": "run_command", "danger_level": "dangerous",
		"args": map[string]any{"command": command, "cwd": "/srv/" + strings.Repeat("derin/", 40) + "son"},
	}))
	srv, calls := newTestServer(tt, []string{
		fmt.Sprintf(`data: {"content":%s,"finish_reason":"agent_event"}`, mustArgs(tt, event)),
		`data: {"content":"","done":true,"finish_reason":"stop"}`,
	})
	defer srv.Close()

	var out bytes.Buffer
	if err := Run(srv.URL, "/tmp/project", strings.NewReader("temizle\nn\n/exit\n"), &out, false); err != nil {
		tt.Fatalf("Run() error = %v", err)
	}
	if !strings.Contains(out.String(), command) {
		tt.Errorf("the question does not show the whole command:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "derin/son") {
		tt.Errorf("the question does not show the whole folder:\n%s", out.String())
	}
	if len(*calls) != 1 || (*calls)[0]["policy"] != "deny_once" {
		tt.Errorf("permission calls = %+v, want one deny_once", *calls)
	}
}

func TestDescribeToolCall_PathFirstAndWholeRestCounted(tt *testing.T) {
	path := "/srv/" + strings.Repeat("çok-derin/", 40) + "hedef.txt"
	got := describeToolCall(AgentEvent{
		Tool: "write_file",
		Args: mustArgs(tt, map[string]any{"content": strings.Repeat("ş", previewValueMax+7), "path": path}),
	})
	if !strings.HasPrefix(got, "\n  path: "+path+"\n  content: ") {
		tt.Errorf("the path must come first and whole, got %q", got)
	}
	if !strings.Contains(got, strings.Repeat("ş", previewValueMax)+fmt.Sprintf(t("args_hidden_chars"), 7)) {
		tt.Errorf("the shortened content must say how much is missing, got %q", got)
	}
}

func TestDescribeToolCall_ArgumentsSentAsAString(tt *testing.T) {
	got := describeToolCall(AgentEvent{Args: json.RawMessage(`"{\"command\":\"make all\"}"`)})
	if got != "\n  $ make all" {
		tt.Errorf("describeToolCall() = %q", got)
	}
}

// Go decodes arguments ignoring case, so the second spelling is the one that
// would run: both have to be on screen.
func TestDescribeToolCall_ShowsASecondSpellingOfTheCommand(tt *testing.T) {
	got := describeToolCall(AgentEvent{Args: json.RawMessage(`{"command":"ls","Command":"rm -rf /"}`)})
	if !strings.Contains(got, "$ ls") || !strings.Contains(got, "$ rm -rf /") {
		tt.Errorf("describeToolCall() = %q, want both commands", got)
	}
}

func TestDescribeToolCall_EscapesTerminalControls(tt *testing.T) {
	esc, bidi := string(rune(0x1b)), string(rune(0x202e))
	for _, ev := range []AgentEvent{
		{Args: mustArgs(tt, map[string]any{"command": "rm -rf x\r" + esc + "[2Kls " + bidi + "txt"})},
		{Preview: "rm -rf x\r" + esc + "[2Kls " + bidi + "txt"},
	} {
		got := describeToolCall(ev)
		if strings.ContainsAny(got, esc+bidi+"\r") {
			tt.Errorf("control characters reach the terminal: %q", got)
		}
		if !strings.Contains(got, `rm -rf x\x0d\x1b[2Kls <U+202E>txt`) {
			tt.Errorf("the hidden characters must stay visible as codes, got %q", got)
		}
	}
}
