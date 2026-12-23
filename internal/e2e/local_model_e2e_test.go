// SPDX-License-Identifier: AGPL-3.0-or-later

package e2e

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"memo/internal/config"
)

// localModelHarness has the stand-in for llama-server (internal/app/testdata) as
// its engine and one model file on disk that nobody ever started.
func localModelHarness(t *testing.T, modelFile string) *Harness {
	t.Helper()
	root := t.TempDir()
	binary := filepath.Join(root, "llama-server")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", binary, "../app/testdata/llama-server").CombinedOutput(); err != nil {
		t.Fatalf("build helper: %v\n%s", err, out)
	}
	models := filepath.Join(root, "models")
	if err := os.MkdirAll(models, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(models, modelFile), []byte("fake model"), 0o600); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	h := newHarness(t, func(cfg *config.AppConfig) {
		cfg.Llama.BinaryPath, cfg.Llama.EngineMode, cfg.Llama.Port = binary, "cpu", port
		cfg.Llama.ModelsDir = models
	})
	h.SetAgentEnabled(false)
	h.SetWebSearchEnabled(false)
	return h
}

// The way of a person who just installed Memo: a model was downloaded, nobody
// started it, "local" is picked and a message is sent.
func TestLocalModel_AMessageStartsItAndIsAnswered(t *testing.T) {
	h := localModelHarness(t, "tiny.gguf")
	h.App.SetActiveProvider("") // not through the API, which would start it already

	events := h.SendMessageStream(h.NewChat(), "merhaba")

	announced := false
	for _, ev := range events {
		if ev.FinishReason == "status" && ev.Content == "model_starting:tiny" {
			announced = true
		}
		if ev.Error != "" {
			t.Fatalf("the turn failed: %s", ev.Error)
		}
	}
	if !announced {
		t.Error("the chat was not told that the model is being started")
	}
	if got := FinalContent(events); !strings.Contains(got, "answer from tiny.gguf") {
		t.Errorf("reply = %q, want the local model's answer", got)
	}

	// The second message finds it running and says nothing about starting.
	for _, ev := range h.SendMessageStream(h.NewChat(), "bir daha") {
		if strings.HasPrefix(ev.Content, "model_starting:") {
			t.Error("the running model was announced as starting")
		}
	}
}

func TestLocalModel_PickingLocalStartsIt(t *testing.T) {
	h := localModelHarness(t, "tiny.gguf")

	resp := h.putJSON("/api/providers/active", map[string]string{"provider": ""})
	var out struct {
		Starting string `json:"starting_model"`
	}
	decodeInto(t, resp, &out)
	if out.Starting != "tiny" {
		t.Errorf("starting_model = %q, want \"tiny\"", out.Starting)
	}
	events := h.SendMessageStream(h.NewChat(), "merhaba")
	if got := FinalContent(events); !strings.Contains(got, "answer from tiny.gguf") {
		t.Errorf("reply = %q, want the local model's answer", got)
	}
}

// A model that cannot be loaded ends the turn with the reason, keeps the message,
// and the start route marks its text as ready to show.
func TestLocalModel_AFailedStartKeepsTheMessageAndSaysWhy(t *testing.T) {
	h := localModelHarness(t, "damaged.gguf")
	h.App.SetActiveProvider("")
	chatID := h.NewChat()

	events := h.SendMessageStream(chatID, "bunu kaybetme")
	last := events[len(events)-1]
	if !strings.Contains(last.Error, "incomplete or damaged") {
		t.Errorf("error = %q, want the reason", last.Error)
	}

	var messages []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	decodeInto(t, h.getJSON("/api/messages?chat_id="+chatID), &messages)
	if len(messages) != 2 || messages[0].Role != "user" || messages[0].Content != "bunu kaybetme" {
		t.Errorf("saved messages = %+v, want the person's message and the reason", messages)
	}

	var local []struct {
		Path string `json:"path"`
	}
	decodeInto(t, h.getJSON("/api/models/local"), &local)
	if len(local) != 1 {
		t.Fatalf("models on disk = %+v, want one", local)
	}
	resp := h.postJSON("/api/models/start", map[string]any{"path": local[0].Path, "gpu_layers": -1})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || resp.Header.Get("X-Memo-Error-Code") != "model_damaged" {
		t.Errorf("start: status %d, code %q; want 500 and model_damaged", resp.StatusCode, resp.Header.Get("X-Memo-Error-Code"))
	}
}
