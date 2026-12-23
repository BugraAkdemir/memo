// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"memo/internal/memory"
)

// TestMemoryForget_AsksFirstAndCanBeUndone drives the real chat endpoint the
// terminal and the app use: /forget lists, /forget! deletes, "Recently
// deleted" shows it and /unforget brings it back — and none of it asks a
// model. The harness has no embedding model, so it also proves that memory
// works by keyword alone.
func TestMemoryForget_AsksFirstAndCanBeUndone(t *testing.T) {
	h := NewHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	chat := h.NewChat()
	say := func(text string) string {
		t.Helper()
		reply := FinalContent(h.SendMessageStream(chat, text))
		if reply == "" {
			t.Fatalf("%q got no answer", text)
		}
		return reply
	}
	say("/remember My dog is called Zeytin")
	say("/remember Zeytinyağı is on the shopping list")

	if reply := say("/forget zeytin"); !strings.Contains(reply, "My dog is called Zeytin") || !strings.Contains(reply, "/forget! zeytin") || strings.Contains(reply, "shopping list") {
		t.Fatalf("preview:\n%s", reply)
	}
	var search struct {
		Results []memory.MemoryResult `json:"results"`
		Total   int                   `json:"total"`
	}
	decodeInto(t, h.getJSON("/api/memory/forget/search?chat_id="+url.QueryEscape(chat)+"&q=ZEYT%C4%B0N"), &search)
	if search.Total != 1 || len(search.Results) != 1 || !knownFact(h, "My dog is called Zeytin") {
		t.Fatalf("search = %+v; nothing may be deleted yet", search)
	}

	say("/forget! zeytin")
	if knownFact(h, "My dog is called Zeytin") || !knownFact(h, "shopping list") {
		t.Fatal("/forget! deleted the wrong fact")
	}
	var deleted struct {
		Results  []memory.DeletedMemory `json:"results"`
		Total    int                    `json:"total"`
		KeepDays int                    `json:"keep_days"`
	}
	decodeInto(t, h.getJSON("/api/memory/deleted"), &deleted)
	if deleted.Total != 1 || deleted.KeepDays != memory.DeletedKeepDays || deleted.Results[0].Reason != memory.ReasonUser {
		t.Fatalf("recently deleted = %+v", deleted)
	}
	say("/unforget")
	if !knownFact(h, "My dog is called Zeytin") {
		t.Fatal("/unforget did not bring it back")
	}
	if n := len(h.Fake.Requests()); n != 0 {
		t.Fatalf("a memory command asked the model %d times", n)
	}
	if code := h.postStatus("/api/memory/explicit/delete", map[string]string{"pattern": "%"}); code != http.StatusBadRequest {
		t.Fatalf("a wildcard delete = %d, want 400", code)
	}
}

// TestMemoryPlainWords_RememberAndForget: the same in ordinary sentences. The
// model is told what was saved; forgetting asks first and needs no model.
func TestMemoryPlainWords_RememberAndForget(t *testing.T) {
	h := NewHarness(t)
	if err := h.App.SetMemoryEnabled(true); err != nil {
		t.Fatal(err)
	}
	chat := h.NewChat()
	h.SendMessageStream(chat, "Remember that my dog is called Zeytin")
	if !knownFact(h, "my dog is called Zeytin") {
		t.Fatal("nothing was saved")
	}
	told := false
	for _, req := range h.Fake.Requests() {
		told = told || strings.Contains(string(req.Raw), "Memo has just saved it")
	}
	if !told {
		t.Fatal("the model was not told that the fact is saved")
	}

	if reply := FinalContent(h.SendMessageStream(chat, "please forget everything about my dog")); !strings.Contains(reply, "my dog is called Zeytin") {
		t.Fatalf("list:\n%s", reply)
	}
	if !knownFact(h, "my dog is called Zeytin") {
		t.Fatal("deleted without asking")
	}
	h.SendMessageStream(chat, "yes")
	if knownFact(h, "my dog is called Zeytin") {
		t.Fatal("still there after yes")
	}
	msgs := h.storedMessages(chat)
	if n := len(msgs); n != 6 {
		t.Fatalf("%d messages in the chat's history, want all 6", n)
	}
}
