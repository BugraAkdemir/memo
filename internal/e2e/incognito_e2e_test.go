// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"io/fs"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/app"
	"memo/internal/config"
	"memo/internal/replcli"
)

// TestIncognito_ChatIDSendIsNotSaved was found live: the Flutter client sends
// chat_id with every message, and that path ignored incognito mode — the
// "private" message was written to the chat's history on disk.
func TestIncognito_ChatIDSendIsNotSaved(t *testing.T) {
	h := NewHarness(t)
	h.SetWebSearchEnabled(false)
	h.Fake.Script = func(callNum int, req FakeChatRequest) FakeChatResponse {
		return FakeChatResponse{Text: "ok"}
	}
	chatID := h.NewChat()
	h.SendMessageStream(chatID, "an earlier, normal message")

	h.postJSON("/api/incognito", map[string]bool{"enabled": true}).Body.Close()
	h.SendMessageStream(chatID, "PRIVATE-MARKER-42")
	h.postJSON("/api/incognito", map[string]bool{"enabled": false}).Body.Close()

	for _, m := range h.storedMessages(chatID) {
		if strings.Contains(m.Content, "PRIVATE-MARKER-42") {
			t.Fatalf("an incognito message was saved to the chat: %+v", m)
		}
	}
	// And the incognito turn must not have been given the chat's history.
	for _, req := range h.Fake.Requests() {
		raw := string(req.Raw)
		if strings.Contains(raw, "PRIVATE-MARKER-42") && strings.Contains(raw, "an earlier, normal message") {
			t.Errorf("the incognito turn was sent the regular chat's history")
		}
	}
}

// drawsPictures gives the harness a model that draws, set as the one for pictures.
func drawsPictures(t *testing.T) *Harness {
	t.Helper()
	h := NewHarness(t)
	h.SetAgentEnabled(false)
	h.SetWebSearchEnabled(false)
	h.Fake.SetImageModels("draw")
	if err := h.App.SetImageConfig(config.ImageConfig{AutoRoute: true, DefaultProvider: "e2e-fake", DefaultModel: "draw"}); err != nil {
		t.Fatal(err)
	}
	return h
}

// With Auto Route a picture is left to the image model, which Incognito never
// asked: "draw a cat" ended with "no provider configured". The picture is there as
// long as the private conversation is, and at no time as a file.
func TestIncognito_AutoRouteDrawsThePictureAndKeepsNone(t *testing.T) {
	h := drawsPictures(t)
	h.App.SetActiveProvider(app.AutoRouteProvider)
	chatID := h.NewChat()
	h.postJSON("/api/incognito", map[string]bool{"enabled": true}).Body.Close()

	path, model := "", ""
	for _, ev := range h.SendMessageStream(chatID, "Draw a picture of a cat") {
		if ev.Error != "" {
			t.Errorf("the turn failed: %s", ev.Error)
		}
		switch ev.FinishReason {
		case "generated_image":
			path = ev.Content
		case "model_route":
			model = ev.Content
		}
	}
	if path == "" || len(h.Fake.ImageRequests()) != 1 || !strings.Contains(model, `"model":"draw"`) {
		t.Fatalf("picture %q, %d requests to the image model, drawn by %s", path, len(h.Fake.ImageRequests()), model)
	}
	if replcli.PrivatePictureNote(path) == "" {
		t.Errorf("a terminal would call %q a saved file", path)
	}
	load := func() (int, string) {
		resp := h.getJSON("/api/image?path=" + url.QueryEscape(path))
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return resp.StatusCode, ""
		}
		if kept := resp.Header.Get("Cache-Control"); kept != "no-store" {
			t.Errorf("a browser may keep the picture on its disk: Cache-Control %q", kept)
		}
		var out struct {
			Data string `json:"data"`
		}
		decodeInto(t, resp, &out)
		return resp.StatusCode, out.Data
	}
	if _, data := load(); data != "data:image/png;base64,"+fakePNG {
		t.Errorf("the app cannot show the picture: %q", data)
	}
	_ = filepath.WalkDir(config.DataDir(), func(file string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.Contains(file, "images") {
			t.Errorf("the private picture is a file: %s", file)
		}
		return nil
	})

	h.postJSON("/api/incognito", map[string]bool{"enabled": false}).Body.Close()
	if status, data := load(); status == http.StatusOK || data != "" {
		t.Errorf("after Incognito the picture is still served (%d, %d bytes)", status, len(data))
	}
	if msgs := h.storedMessages(chatID); len(msgs) != 0 {
		t.Errorf("the private turn was saved to the chat: %+v", msgs)
	}
}

// A model the person chose keeps the words of an Incognito chat to itself, also a
// request for a picture: only Auto Route may hand them to another one.
func TestIncognito_ChosenModelIsNotLeftForAPicture(t *testing.T) {
	h := drawsPictures(t)
	chatID := h.NewChat()
	h.postJSON("/api/incognito", map[string]bool{"enabled": true}).Body.Close()
	answer := ""
	for _, ev := range h.SendMessageStream(chatID, "Draw a picture of a cat") {
		if ev.FinishReason == "" {
			answer += ev.Content
		}
	}
	if answer != "ok" || len(h.Fake.ImageRequests()) != 0 {
		t.Errorf("answer %q, %d requests to the image model; want the chosen model's answer alone", answer, len(h.Fake.ImageRequests()))
	}
}
