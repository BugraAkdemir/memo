// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/observer"
	"memo/internal/orchestra"
	"memo/internal/proactive"
	"memo/internal/provider"
)

// addHomeProvider sets up a second provider next to the one the chats use.
func addHomeProvider(t *testing.T, h *Harness, enabled bool) *FakeProvider {
	t.Helper()
	home := NewFakeProvider(t)
	setHomeProvider(t, h, home, enabled)
	return home
}

func setHomeProvider(t *testing.T, h *Harness, home *FakeProvider, enabled bool) {
	t.Helper()
	if err := h.App.UpdateProvider(provider.ProviderConfig{
		Type: provider.ProviderCustom, Name: "home", BaseURL: home.Srv.URL,
		Model: "home-model", APIKey: "e2e-home-key", Enabled: enabled,
	}); err != nil {
		t.Error(err)
	}
}

// createListFromTaskMd writes body as the Task.md of a new project chat.
func createListFromTaskMd(t *testing.T, h *Harness, body string) TaskList {
	t.Helper()
	dir := t.TempDir()
	md := filepath.Join(dir, "Task.md")
	if err := os.WriteFile(md, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	resp := h.postJSON("/api/tasklists", map[string]any{
		"chat_id": h.NewAgentChat(dir), "title": "PRIVATE_LIST", "task_md_path": md,
	})
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		t.Fatalf("POST /api/tasklists: status %d, body: %s", resp.StatusCode, b)
	}
	var tl TaskList
	decodeInto(t, resp, &tl)
	return tl
}

func isClosingReport(req FakeChatRequest) bool {
	return strings.Contains(string(req.Raw), "KAPANIŞ RAPORU")
}

// waitForClosingReport waits for the last request of a list, which goes out after
// the list has its final status.
func waitForClosingReport(t *testing.T, fp *FakeProvider) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		for _, req := range fp.Requests() {
			if isClosingReport(req) {
				return
			}
		}
	}
	t.Errorf("the closing report was not asked for: %d requests", len(fp.Requests()))
}

// wantNothingAt gives a late request (the closing report) time to arrive.
func wantNothingAt(t *testing.T, fp *FakeProvider) {
	t.Helper()
	for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if len(fp.Requests()) > 0 {
			break
		}
	}
	for i, req := range fp.Requests() {
		t.Errorf("request %d went to the provider in use:\n%.600s", i+1, req.Raw)
	}
}

func chatTexts(t *testing.T, h *Harness, chatID string) string {
	t.Helper()
	var msgs []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	decodeInto(t, h.getJSON("/api/messages?chat_id="+chatID), &msgs)
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(m.Role + ": " + m.Content + "\n")
	}
	return sb.String()
}

// Everything a list sends goes to the provider it names: the items, big ones and
// second tries too, the reviews, the closing report and a message to the list. In
// a chat without Code Mode there would also be its title and the dates in the
// text, and with Orchestra on other models would take part. The same goes for the
// check of an answer and for what Memo suggests, and it works as well when the
// chats use a model that draws or the one on this computer, and that one does not
// run.
func TestTaskList_NamedProviderGetsEverything(t *testing.T) {
	for _, setup := range []string{"plain", "orchestra", "local model in use", "answers are checked", "a habit to mention", "an open suggestion", "a model that draws"} {
		t.Run(setup, func(t *testing.T) {
			h := newHarness(t, func(cfg *config.AppConfig) {
				now := time.Now()
				switch setup {
				case "answers are checked":
					cfg.Learning = config.LearningConfig{VerificationEnabled: true, DecisionProvider: "e2e-fake", DecisionModel: "fake-model"}
					return
				case "a habit to mention":
					if err := observer.NewPatternStore(config.DataPath("profile", "patterns.json")).Save([]observer.TimePattern{{
						ID: "time:coding", ActivityType: "coding", TimePeakSeconds: now.Hour()*3600 + now.Minute()*60, StdDevSeconds: 3600,
						Confidence: 0.9, DaysActive: [7]bool{true, true, true, true, true, true, true}, WeightedScore: 1, LastSeen: now,
					}}); err != nil {
						t.Fatal(err)
					}
				case "an open suggestion":
					if err := proactive.NewPendingStore(config.DataPath("profile", "pending.json")).Set(proactive.PendingSuggestion{
						ID: "p1", Message: "coding", PatternID: "time:coding", Action: proactive.ActionAmbient, CreatedAt: now,
					}); err != nil {
						t.Fatal(err)
					}
				default:
					return
				}
				cfg.Proactive = config.ProactiveConfig{Enabled: true, Level: "subtle"}
			})
			home := addHomeProvider(t, h, true)
			question := "a private question about the meeting tomorrow at 15:30"
			switch setup {
			case "local model in use":
				h.App.SetActiveProvider("")
			case "a model that draws":
				h.Fake.SetImageModels("fake-model", "fake-image")
				if err := h.App.SetImageConfig(config.ImageConfig{AutoRoute: true, DefaultProvider: "e2e-fake", DefaultModel: "fake-image"}); err != nil {
					t.Fatal(err)
				}
				question = "draw me a picture for " + question
			}
			var reviews atomic.Int32
			home.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
				if isReviewCall(req) {
					if reviews.Add(1) == 1 {
						return FakeChatResponse{Text: `{"approved": false, "feedback": "try again"}`}
					}
					return FakeChatResponse{Text: `{"approved": true, "feedback": ""}`}
				}
				return FakeChatResponse{Text: "done"}
			}
			tl := createListFromTaskMd(t, h, "# mod: worker\n# sağlayıcı: home\n\n"+
				"- [ ] private meeting tomorrow at 15:30\n- [ ] [parallel] second private item\n")
			if setup != "plain" {
				h.postJSON("/api/chats/code-mode", map[string]any{"id": tl.ChatID, "enabled": false}).Body.Close()
			}
			if setup == "orchestra" {
				if err := h.App.UpdateOrchestraConfig(orchestra.OrchestraConfig{
					Enabled: true, ChiefType: "e2e-fake", ChiefModel: "fake-model",
					Roles: []orchestra.RoleConfig{{Role: orchestra.RoleReviewer, Enabled: true, ModelType: "e2e-fake", ModelName: "fake-model"}},
				}); err != nil {
					t.Fatal(err)
				}
			}
			h.StartTaskList(tl.ID)
			if final := h.WaitForTaskStatus(tl.ID, 20*time.Second, "done", "failed"); final.Status != "done" {
				t.Fatalf("list = %+v", final)
			}
			waitForClosingReport(t, home)
			resp := h.postJSON("/api/tasks/"+tl.ID+"/inject", map[string]string{"text": question})
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("message to the list: status %d", resp.StatusCode)
			}
			asked := false
			for _, req := range home.Requests() {
				if strings.Contains(string(req.Raw), "a private question about the meeting") {
					asked = true
					if strings.Contains(string(req.Raw), `"spawn_agent"`) {
						t.Error("a sub-agent is offered, and its result would go to the provider in use")
					}
				}
				if req.Model != "home-model" {
					t.Errorf("a request asks for the model %q of another provider", req.Model)
				}
			}
			if !asked {
				t.Error("the message to the list did not reach the provider it names")
			}
			wantNothingAt(t, h.Fake)
			if n := len(h.Fake.ImageRequests()); n != 0 {
				t.Errorf("%d texts of the list went to the model that draws", n)
			}
		})
	}
}

// The three roles of a list with a plan: the plan, the steps, the checks, and what
// is said about the list at the end.
func TestTaskList_NamedRolesGetEverythingOfAPlan(t *testing.T) {
	h := NewHarness(t)
	home := addHomeProvider(t, h, true)
	home.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
		body := string(req.Raw)
		switch {
		case strings.Contains(body, "kıdemli planlayıcısın"):
			return FakeChatResponse{Text: `{"steps":[{"id":"S1","item_id":"1","text":"a private step","acceptance_checks":[{"kind":"fuzzy","spec":"a private rule"}]}]}`}
		case strings.Contains(body, "Sen bir denetleyicisin"):
			return FakeChatResponse{Text: `{"approved": true, "feedback": ""}`}
		}
		return FakeChatResponse{Text: "done"}
	}
	tl := createListFromTaskMd(t, h, "# planlayıcı: home\n# kodlayıcı: home/home-model\n# doğrulayıcı: home-model\n\n- [ ] first private item\n")
	h.StartTaskList(tl.ID)
	if final := h.WaitForTaskStatus(tl.ID, 20*time.Second, "awaiting-plan-approval", "done", "failed"); final.Status == "awaiting-plan-approval" {
		h.ApprovePlan(tl.ID)
	}
	if final := h.WaitForTaskStatus(tl.ID, 30*time.Second, "done", "failed"); final.Status != "done" {
		t.Fatalf("list = %+v", final)
	}
	waitForClosingReport(t, home)
	if got := len(home.Requests()); got != 4 {
		t.Errorf("%d requests, want the plan, the step, its check and the closing report", got)
	}
	wantNothingAt(t, h.Fake)
}

// "local" and a model runs here: nothing leaves this computer, whether the chats use
// that model too or another provider. The other provider is set up to draw, to find
// dates in a message or to check an answer, and still hears nothing of the list. The
// last one is a message to a list while the model is not started yet.
func TestTaskList_LocalKeepsEverythingHere(t *testing.T) {
	for _, tc := range []struct {
		name, inUse, setUpFor string
		started               bool
	}{
		{"another provider in use", "e2e-fake", "pictures", true},
		{"the local model in use, pictures", "", "pictures", true},
		{"the local model in use, dates", "", "dates", true},
		{"the local model in use, checks", "", "checks", true},
		{"the local model not started yet", "", "pictures", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := localModelHarness(t, "tiny.gguf")
			question := "a private question about the meeting tomorrow at 15:30"
			var err error
			switch tc.setUpFor {
			case "pictures":
				h.Fake.SetImageModels("fake-image")
				err = h.App.SetImageConfig(config.ImageConfig{AutoRoute: true, DefaultProvider: "e2e-fake", DefaultModel: "fake-image"})
				question = "draw me a picture for " + question
			case "dates":
				err = h.App.UpdateDecisionSettings(true, "e2e-fake", "fake-model")
			case "checks":
				err = h.App.UpdateDecisionReviewSettings(false, "e2e-fake", "fake-model", true, 0, 0)
			}
			if err != nil {
				t.Fatal(err)
			}
			tl := createListFromTaskMd(t, h, "# mod: worker\n# sağlayıcı: local\n\n- [ ] private meeting tomorrow at 15:30\n")
			h.postJSON("/api/chats/code-mode", map[string]any{"id": tl.ChatID, "enabled": false}).Body.Close()
			h.App.SetActiveProvider("")
			if tc.started {
				h.App.StartRememberedLocalModel()
				for deadline := time.Now().Add(20 * time.Second); !h.App.GetLocalModelStatus().Running; time.Sleep(20 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("the local model does not start")
					}
				}
				h.App.SetActiveProvider(tc.inUse)
				h.StartTaskList(tl.ID)
				// It gives the same answer to everything, so nobody accepts the work.
				if final := h.WaitForTaskStatus(tl.ID, 30*time.Second, "done", "failed"); !strings.Contains(final.Items[0].Note, "gave no clear verdict") {
					t.Errorf("list = %+v", final)
				}
			}
			resp := h.postJSON("/api/tasks/"+tl.ID+"/inject", map[string]string{"text": question})
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if want := `{"reply":"answer from tiny.gguf"}`; resp.StatusCode != http.StatusOK || strings.TrimSpace(string(body)) != want {
				t.Errorf("message to the list: status %d, %s, want %s", resp.StatusCode, body, want)
			}
			wantNothingAt(t, h.Fake)
			if n := len(h.Fake.ImageRequests()); n != 0 {
				t.Errorf("%d texts of the list went to the model that draws", n)
			}
		})
	}
}

// "local" and no model runs here: the list says so, and the closing message is
// made without a model.
func TestTaskList_LocalWithoutAModelSendsNothing(t *testing.T) {
	for name, header := range map[string]string{
		"directly": "# mod: worker\n# sağlayıcı: local\n",
		"planned":  "# sağlayıcı: local\n",
		"roles":    "# planlayıcı: local\n# kodlayıcı: local\n# doğrulayıcı: local\n",
	} {
		t.Run(name, func(t *testing.T) {
			h := NewHarness(t)
			tl := createListFromTaskMd(t, h, header+"\n- [ ] first private item\n- [ ] second private item\n")
			h.StartTaskList(tl.ID)
			final := h.WaitForTaskStatus(tl.ID, 20*time.Second, "done", "failed")
			if final.Status != "failed" || !strings.Contains(final.Note, "The local model is chosen here") {
				t.Errorf("list = %+v", final)
			}
			wantNothingAt(t, h.Fake)
			if chat := chatTexts(t, h, tl.ChatID); !strings.Contains(chat, "The local model is chosen here") {
				t.Errorf("chat does not say why:\n%s", chat)
			}
		})
	}
}

// A name that cannot be used: the list does not start and says which name it is.
func TestTaskList_DoesNotStartWithAnUnusableProvider(t *testing.T) {
	for _, tc := range []struct{ header, want string }{
		{"# mod: worker\n# sağlayıcı: home\n", `"home", but this provider is switched off`},
		{"# mod: worker\n# sağlayıcı: hoome\n", `"hoome", but Memo has no provider`},
		{"# sağlayıcı: home\n", `"home", but this provider is switched off`},
		{"# doğrulayıcı: home/llama\n", `"home/llama", but this provider is switched off`},
	} {
		t.Run(tc.header, func(t *testing.T) {
			h := NewHarness(t)
			addHomeProvider(t, h, false)
			tl := createListFromTaskMd(t, h, tc.header+"\n- [ ] first private item\n")
			resp := h.postJSON("/api/tasklists/"+tl.ID+"/start", map[string]any{})
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK || !strings.Contains(string(body), "Nothing was sent anywhere else.") {
				t.Errorf("start: status %d, %s", resp.StatusCode, body)
			}
			if got := h.GetTaskList(tl.ID); !strings.Contains(got.Note, tc.want) {
				t.Errorf("Tasks page: %q", got.Note)
			}
			if chat := chatTexts(t, h, tl.ChatID); !strings.Contains(chat, tc.want) {
				t.Errorf("chat:\n%s", chat)
			}
			wantNothingAt(t, h.Fake)
		})
	}
}

// The provider is switched off while the list works, after an item or in the middle
// of an answer: it ends there, and the rest of it does not go to the one the chats use.
func TestTaskList_EndsWhenItsProviderIsLost(t *testing.T) {
	for first, duringReview := range map[string]bool{"done": true, "pending": false} {
		t.Run("first item "+first, func(t *testing.T) {
			h := NewHarness(t)
			home := addHomeProvider(t, h, true)
			home.Script = func(_ int, req FakeChatRequest) FakeChatResponse {
				if isReviewCall(req) == duringReview {
					setHomeProvider(t, h, home, false)
					if !duringReview {
						panic(http.ErrAbortHandler) // cuts the connection
					}
					return FakeChatResponse{Text: `{"approved": true, "feedback": ""}`}
				}
				return FakeChatResponse{Text: "done"}
			}
			tl := createListFromTaskMd(t, h, "# mod: worker\n# sağlayıcı: home\n\n- [ ] first private item\n- [ ] second private item\n")
			h.StartTaskList(tl.ID)
			final := h.WaitForTaskStatus(tl.ID, 20*time.Second, "done", "failed")
			if final.Status != "failed" || !strings.Contains(final.Note, `"home", but this provider is switched off`) {
				t.Errorf("list = %+v", final)
			}
			if final.Items[0].Status != first || final.Items[1].Status != "pending" {
				t.Errorf("items = %+v, want the first %s and the second still to do", final.Items, first)
			}
			wantNothingAt(t, h.Fake)
		})
	}
}
