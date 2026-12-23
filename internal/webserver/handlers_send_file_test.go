package webserver

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"memo/internal/api"
)

type uploadBridge struct {
	*swarmStubBridge
	chatID, msg, name string
	data              []byte
	picture           bool
}

func (b *uploadBridge) SendAttachmentStream(_ context.Context, chatID, userMsg, name string, data []byte, picture bool) <-chan api.StreamChunk {
	b.chatID, b.msg, b.name, b.data, b.picture = chatID, userMsg, name, data, picture
	ch := make(chan api.StreamChunk, 1)
	ch <- api.StreamChunk{Content: "seen", Done: true}
	close(ch)
	return ch
}

func uploadRequest(t *testing.T, fields map[string]string, name string, content []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/send_file/stream", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// The upload names its chat. Without that, a file sent in one chat landed in
// whichever chat another device had opened last.
func TestSendFileStream_HandsTheUploadToItsChat(t *testing.T) {
	b := &uploadBridge{swarmStubBridge: &swarmStubBridge{}}
	s := &Server{fullBridge: b}

	w := httptest.NewRecorder()
	s.handleSendFileStream(w, uploadRequest(t, map[string]string{"message": "read this", "chat_id": "chat-A"}, "kira.txt", []byte("text")))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "seen") {
		t.Fatalf("status %d, body %s", w.Code, w.Body.String())
	}
	if b.chatID != "chat-A" || b.msg != "read this" || b.name != "kira.txt" || string(b.data) != "text" || b.picture {
		t.Errorf("handed over chat=%q msg=%q name=%q data=%q picture=%v", b.chatID, b.msg, b.name, b.data, b.picture)
	}

	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{1}, 32)...)
	s.handleSendFileStream(httptest.NewRecorder(), uploadRequest(t, map[string]string{"message": "look"}, "photo.png", png))
	if !b.picture || b.chatID != "" {
		t.Errorf("picture=%v chat=%q, want a picture for the open chat", b.picture, b.chatID)
	}
}
