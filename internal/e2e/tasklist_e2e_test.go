// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"strings"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/provider"
)

// isReviewCall detects a taskloop chief-review call by its distinctive
// system prompt text (taskloop.ChiefReviewSystemPrompt) rather than by call
// order — worker and review calls both go through the same active
// provider, and their relative ordering isn't a contract this test should
// depend on.
func isReviewCall(req FakeChatRequest) bool {
	for _, m := range req.Messages {
		if strings.Contains(string(m), "görev denetleyicisisin") {
			return true
		}
	}
	return false
}

// TestTaskList_WorkerModeItemRunsToCompletion is the real E2E proof behind
// BUG-PLAN10/12's territory: a real Self-Driving task list, created through
// the real REST API, actually executed by the real taskloop.Engine — real
// worker turn, real chief-review turn, real state persistence — reaching
// "done" for real, not asserted against a mocked engine.
func TestTaskList_WorkerModeItemRunsToCompletion(t *testing.T) {
	h := NewHarness(t)

	h.Fake.Script = func(callNum int, req FakeChatRequest) FakeChatResponse {
		if isReviewCall(req) {
			return FakeChatResponse{Text: `{"approved": true, "feedback": ""}`}
		}
		return FakeChatResponse{Text: "iş tamamlandı"}
	}

	chatID := h.NewAgentChat(t.TempDir())
	tl := h.CreateTaskList(chatID, "e2e test list", []string{"tek maddelik iş"})
	h.StartTaskList(tl.ID)
	if tl.ID == "" {
		t.Fatal("CreateTaskList returned an empty id")
	}
	if len(tl.Items) != 1 {
		t.Fatalf("got %d items, want 1: %+v", len(tl.Items), tl.Items)
	}

	final := h.WaitForTaskStatus(tl.ID, 10*time.Second, "done", "failed")
	if final.Status != "done" {
		t.Fatalf("task list ended in status %q, want done: items=%+v", final.Status, final.Items)
	}
	if len(final.Items) != 1 || final.Items[0].Status != "done" {
		t.Errorf("item status = %+v, want a single done item", final.Items)
	}
}

// TestTaskList_ChiefReviewRejectionKeepsItemRunning proves the review gate
// actually gates: a first "not approved" verdict must NOT mark the item
// done — only after a second attempt gets approved does the list finish.
// A mocked-engine unit test can assert the state machine's transition
// table; it can't prove the real chief-review call's JSON response is what
// actually drives that transition end to end.
func TestTaskList_ChiefReviewRejectionKeepsItemRunning(t *testing.T) {
	h := NewHarness(t)

	reviewCalls := 0
	h.Fake.Script = func(callNum int, req FakeChatRequest) FakeChatResponse {
		if isReviewCall(req) {
			reviewCalls++
			if reviewCalls == 1 {
				return FakeChatResponse{Text: `{"approved": false, "feedback": "eksik, tekrar dene"}`}
			}
			return FakeChatResponse{Text: `{"approved": true, "feedback": ""}`}
		}
		return FakeChatResponse{Text: "iş tamamlandı"}
	}

	chatID := h.NewAgentChat(t.TempDir())
	tl := h.CreateTaskList(chatID, "e2e retry list", []string{"tek maddelik iş"})
	h.StartTaskList(tl.ID)

	final := h.WaitForTaskStatus(tl.ID, 10*time.Second, "done", "failed")
	if final.Status != "done" {
		t.Fatalf("task list ended in status %q, want done after the second review approved it: items=%+v", final.Status, final.Items)
	}
	if reviewCalls < 2 {
		t.Errorf("expected at least 2 chief-review calls (one rejection, one approval), got %d", reviewCalls)
	}
}

// A list that waits or gives up says why in the language of the person, and what
// they can do. An English interface used to show "işçi hatası: ⚠️ [custom] status
// 401 …" and "JSON ayrıştırılamadı: invalid character 'E' …".
func TestTaskList_SaysWhyInThePersonsLanguage(t *testing.T) {
	refuse := func(status int) FakeChatResponse {
		return FakeChatResponse{Status: status, RawBody: `{"error":{"message":"RAW_DETAIL"}}`}
	}
	plan := `{"steps":[{"id":"S1","item_id":"1","text":"write it","acceptance_checks":[{"kind":"command","spec":"test -f missing.txt"}]}]}`
	for _, tc := range []struct {
		name, status string
		planned      bool
		setup        func(h *Harness)
		answer       func(req FakeChatRequest) FakeChatResponse
		en, tr       string
	}{
		{name: "provider switched off", status: "failed",
			setup: func(h *Harness) {
				if err := h.App.UpdateProvider(provider.ProviderConfig{Type: provider.ProviderCustom, Name: "e2e-fake", BaseURL: h.Fake.Srv.URL, Model: "fake-model"}); err != nil {
					t.Error(err)
				}
			},
			en: "Add an API provider under Settings > Providers or start a local model.", tr: "bir API sağlayıcısı ekleyin veya yerel bir model başlatın."},
		{name: "no model at all", status: "failed",
			setup: func(h *Harness) { h.App.SetActiveProvider("") },
			en:    "Download one on the Models screen or add an API provider in Settings.", tr: "bir model indir ya da Ayarlar'dan bir API sağlayıcısı ekle."},
		{name: "wrong key", status: "waiting-user",
			answer: func(FakeChatRequest) FakeChatResponse { return refuse(401) },
			en:     "Check it under Settings › API Providers.", tr: "anahtarı kontrol et."},
		{name: "outage", status: "waiting-limit",
			answer: func(FakeChatRequest) FakeChatResponse { return refuse(503) },
			en:     "Try again in a moment or pick another model.", tr: "Biraz sonra tekrar dene ya da başka bir model seç."},
		{name: "no verdict", status: "failed",
			answer: func(FakeChatRequest) FakeChatResponse {
				return FakeChatResponse{Text: "RAW_DETAIL everything looks fine"}
			},
			en: "gave no clear verdict. Try again or choose another model.", tr: "anlaşılır bir karar vermedi. Yeniden dene ya da başka bir model seç."},
		{name: "review fails", status: "failed",
			answer: func(req FakeChatRequest) FakeChatResponse {
				if isReviewCall(req) {
					return refuse(500)
				}
				return FakeChatResponse{Text: "done"}
			},
			en: "Try again in a moment or pick another model.", tr: "Biraz sonra tekrar dene ya da başka bir model seç."},
		{name: "check", status: "failed", planned: true,
			answer: func(req FakeChatRequest) FakeChatResponse {
				if strings.Contains(string(req.Raw), "bir görev listesinin") {
					return FakeChatResponse{Text: plan}
				}
				return FakeChatResponse{Text: "done"}
			},
			en: `the command "test -f missing.txt" failed`, tr: `"test -f missing.txt" komutu hata verdi`},
	} {
		for lang, want := range map[string]string{"en": tc.en, "tr": tc.tr} {
			t.Run(tc.name+" "+lang, func(t *testing.T) {
				h := newHarness(t, func(cfg *config.AppConfig) {
					cfg.Identity.UILanguage = lang
					cfg.TaskLoop.MaxExecutorAttempts = 1
				})
				if tc.answer != nil {
					h.Fake.Script = func(_ int, req FakeChatRequest) FakeChatResponse { return tc.answer(req) }
				}
				header := "# mod: worker\n"
				if tc.planned {
					header = "# onay: otomatik\n"
				}
				tl := createListFromTaskMd(t, h, header+"\n- [ ] an item\n")
				if tc.setup != nil {
					tc.setup(h)
				}
				h.StartTaskList(tl.ID)
				final := h.WaitForTaskStatus(tl.ID, 20*time.Second, "waiting-user", "waiting-limit", "done", "failed")
				note := final.Note + final.Items[0].Note
				if final.Status != tc.status || !strings.Contains(note, want) {
					t.Errorf("Tasks page: %s, %q", final.Status, note)
				}
				var said string // what the chat says about the list
				for deadline := time.Now().Add(5 * time.Second); said == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
					for _, m := range h.storedMessages(tl.ChatID) {
						if strings.HasPrefix(m.Content, "⏳") || strings.HasPrefix(m.Content, "⛔") || strings.HasPrefix(m.Content, "❌") {
							said += m.Content + "\n"
						}
					}
				}
				if !strings.Contains(said, want) {
					t.Errorf("chat: %q", said)
				}
				for _, raw := range []string{"RAW_DETAIL", "[custom]", "JSON", "invalid character", "işçi hatası", "CEO"} {
					if strings.Contains(note+said, raw) {
						t.Errorf("%q is shown:\n%s\n%s", raw, note, said)
					}
				}
				if lang == "en" && strings.ContainsAny(note+said, "ğışĞİŞ") {
					t.Errorf("Turkish in an English interface:\n%s\n%s", note, said)
				}
			})
		}
	}
}
