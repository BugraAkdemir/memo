// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/config"
)

// An account without permissions "can only chat". It shares the chat list, so
// it can also write into the owner's project chat: that turn used to run with
// the agent's tools, and the request option auto_permission even answered the
// questions they ask. Now it is answered, but without any tool.
func TestChatOnlyAccount_GetsNoAgentToolsInAProjectChat(t *testing.T) {
	h := NewHarness(t)
	h.SetAgentEnabled(true)
	if _, err := h.App.CreateAdminAccount("owner", "owner-password"); err != nil {
		t.Fatal(err)
	}
	if err := h.App.CreateAccount("kid", "kids-password", "user", config.AccountPermissions{}); err != nil {
		t.Fatal(err)
	}
	session, _, err := h.App.LoginRemotePassword("10.0.0.7", "kid", "kids-password", false)
	if err != nil {
		t.Fatal(err)
	}

	projectDir := t.TempDir()
	target := filepath.Join(projectDir, "keep-me.txt")
	if err := os.WriteFile(target, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	h.Fake.Script = func(callNum int, req FakeChatRequest) FakeChatResponse {
		if len(req.Tools) > 0 && callNum == 1 {
			return FakeChatResponse{ToolCalls: []FakeToolCall{{ID: "c1", Name: "delete_file", Arguments: `{"path":"keep-me.txt"}`}}}
		}
		return FakeChatResponse{Text: "ok"}
	}
	chatID := h.NewAgentChat(projectDir)

	body, _ := json.Marshal(map[string]any{
		"chat_id": chatID, "message": "delete keep-me.txt",
		"options": map[string]any{"auto_permission": true},
	})
	req, err := http.NewRequest(http.MethodPost, h.BaseURL+"/api/send/stream", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Memo-Token", session)
	resp, err := h.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a chat-only account must still be able to chat: status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() { // to the end of the turn
		if strings.Contains(scanner.Text(), "permission_request") {
			t.Fatal("the turn of a chat-only account asked to run a tool")
		}
	}

	if _, err := os.Stat(target); err != nil {
		t.Fatalf("an account without the agent permission deleted a file: %v", err)
	}
	for _, r := range h.Fake.Requests() {
		for _, tool := range r.Tools {
			if bytes.Contains(tool, []byte("delete_file")) || bytes.Contains(tool, []byte("run_command")) {
				t.Fatalf("the model was offered an agent tool for a chat-only account: %s", tool)
			}
		}
	}
}
