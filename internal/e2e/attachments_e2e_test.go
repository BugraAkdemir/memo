// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func (h *Harness) upload(chatID, message, name string, content []byte) string {
	h.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	mw.WriteField("message", message)
	mw.WriteField("chat_id", chatID)
	fw, _ := mw.CreateFormFile("file", name)
	fw.Write(content)
	mw.Close()
	resp, err := http.Post(h.BaseURL+"/api/send_file/stream", mw.FormDataContentType(), &body)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	stream, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("upload: status %d: %s", resp.StatusCode, stream)
	}
	return string(stream)
}

// A file belongs to the chat it was sent in, whatever chat another device opened
// last, and the next question can still be about it.
func TestUpload_GoesToItsOwnChatAndIsRemembered(t *testing.T) {
	h := NewHarness(t)
	h.SetWebSearchEnabled(false)
	h.Fake.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
		if bytes.Contains(req.Raw, []byte("deposit is 24000")) {
			return FakeChatResponse{Text: "I can see the contract"}
		}
		return FakeChatResponse{Text: "what contract?"}
	}
	chatID := h.NewChat()
	other := h.NewChat()
	h.postJSON("/api/chats/switch", map[string]string{"id": other}).Body.Close()

	h.upload(chatID, "", "contract.txt", []byte("The deposit is 24000."))
	h.SendMessageStream(chatID, "how much was it?")

	var msgs []struct {
		Role     string `json:"role"`
		Content  string `json:"content"`
		FileName string `json:"file_name"`
	}
	decodeInto(t, h.getJSON("/api/messages?chat_id="+chatID), &msgs)
	if len(msgs) != 4 || msgs[0].FileName != "contract.txt" || msgs[0].Content != "" {
		t.Fatalf("chat = %+v, want two questions with answers and the file's name", msgs)
	}
	if msgs[1].Content != "I can see the contract" || msgs[3].Content != "I can see the contract" {
		t.Errorf("answers %q and %q, want both to know the contract", msgs[1].Content, msgs[3].Content)
	}
	decodeInto(t, h.getJSON("/api/messages?chat_id="+other), &msgs)
	if len(msgs) != 0 {
		t.Errorf("the upload reached the open chat: %+v", msgs)
	}
}

// "Fix this" with a screenshot in a project chat needs the tools of that chat,
// also when agent mode is off everywhere else.
func TestUpload_InAProjectChatKeepsItsTools(t *testing.T) {
	h := NewHarness(t)
	h.SetWebSearchEnabled(false)
	h.SetAgentEnabled(false)
	var tools atomic.Int64
	h.Fake.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
		if n := int64(len(req.Tools)); n > tools.Load() {
			tools.Store(n)
		}
		return FakeChatResponse{Text: "done"}
	}
	chatID := h.NewAgentChat(t.TempDir())
	stream := h.upload(chatID, "fix this", "screenshot.png", onePixelPNG)
	if strings.Contains(stream, `"error"`) {
		t.Fatalf("the turn failed: %s", stream)
	}
	if tools.Load() == 0 {
		t.Error("the model got no tools in a project chat")
	}
}
