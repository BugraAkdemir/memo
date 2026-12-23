// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type turnStatus struct {
	Running    bool `json:"running"`
	Permission *struct {
		RequestID string `json:"request_id"`
		Tool      string `json:"tool"`
		WaitSecs  int    `json:"wait_secs"`
	} `json:"permission"`
}

func (h *Harness) turnStatus(chatID string) turnStatus {
	h.t.Helper()
	var st turnStatus
	decodeInto(h.t, h.getJSON("/api/chats/turn?chat_id="+chatID), &st)
	return st
}

func (h *Harness) waitForTurn(chatID, what string, ok func(turnStatus) bool) turnStatus {
	h.t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if st := h.turnStatus(chatID); ok(st) {
			return st
		}
	}
	h.t.Fatalf("timed out: %s", what)
	return turnStatus{}
}

// TestLeavingAChat_TheAnswerIsStillWritten drops a real connection in the middle
// of an answer — another chat was opened, the phone locked, the Wi-Fi went away —
// and finds the whole answer in the chat afterwards. It used to be saved as
// "Response stopped".
func TestLeavingAChat_TheAnswerIsStillWritten(t *testing.T) {
	h := NewHarness(t)
	h.SetWebSearchEnabled(false)
	asked := make(chan struct{}, 8)
	release := make(chan struct{})
	h.Fake.Script = func(int, FakeChatRequest) FakeChatResponse {
		asked <- struct{}{}
		<-release
		return FakeChatResponse{Text: "the whole answer"}
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	chatID := h.NewChat()
	resp := h.postJSON("/api/send/stream", map[string]any{"chat_id": chatID, "message": "a long question"})
	select {
	case <-asked:
	case <-time.After(10 * time.Second):
		t.Fatal("the model was never asked")
	}
	resp.Body.Close() // the client is gone

	if !h.turnStatus(chatID).Running {
		t.Fatal("the turn ended together with its connection")
	}
	close(release)
	h.waitForTurn(chatID, "the turn never finished", func(st turnStatus) bool { return !st.Running })

	msgs := h.storedMessages(chatID)
	if len(msgs) != 2 || msgs[1].Content != "the whole answer" {
		t.Fatalf("stored %+v, want the question and the whole answer", msgs)
	}
}

// TestLeavingAChat_ItsQuestionCanStillBeAnswered: an agent asks for permission
// while the person is looking at another chat. The question used to be asked into
// a closed connection, and the turn was dropped after a minute.
func TestLeavingAChat_ItsQuestionCanStillBeAnswered(t *testing.T) {
	h := NewHarness(t)
	h.SetAgentEnabled(true)
	projectDir := t.TempDir()
	target := filepath.Join(projectDir, "delete-me.txt")
	if err := os.WriteFile(target, []byte("bye"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.Fake.Script = func(callNum int, req FakeChatRequest) FakeChatResponse {
		if len(req.Tools) > 0 && !strings.Contains(string(req.Raw), "call_1") {
			return FakeChatResponse{ToolCalls: []FakeToolCall{{ID: "call_1", Name: "delete_file", Arguments: `{"path":"delete-me.txt"}`}}}
		}
		return FakeChatResponse{Text: "deleted"}
	}

	chatID := h.NewAgentChat(projectDir)
	resp := h.postJSON("/api/send/stream", map[string]any{"chat_id": chatID, "message": "delete the file"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	resp.Body.Close()

	st := h.waitForTurn(chatID, "the question was never asked", func(st turnStatus) bool { return st.Permission != nil })
	if st.Permission.Tool != "delete_file" || st.Permission.WaitSecs <= 60 {
		t.Errorf("question = %+v, want delete_file with minutes to answer", st.Permission)
	}
	h.ResolveAgentPermission(st.Permission.RequestID, "allow_once")
	h.waitForTurn(chatID, "the turn never finished", func(st turnStatus) bool { return !st.Running })
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("the approved tool did not run: %v", err)
	}
}
