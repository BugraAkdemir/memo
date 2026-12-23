package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"memo/internal/config"
	"memo/internal/replcli"
)

// doctorServer is a backend that answers what the test puts in answers.
func doctorServer(t *testing.T, answers map[string]any) *replcli.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return replcli.NewClient(srv.URL)
}

func healthyAnswers() map[string]any {
	return map[string]any{
		"/api/status":                  map[string]string{"status": "ok"},
		"/api/version":                 map[string]string{"version": "5.3.0"},
		"/api/version/check":           map[string]string{"latest": ""},
		"/api/providers/active":        map[string]string{"provider": ""},
		"/api/models/status":           map[string]any{"running": true, "model_name": "qwen3", "port": 8081},
		"/api/models/local":            []map[string]any{{"filename": "qwen3.gguf"}, {"filename": "nomic.gguf", "is_embedding": true}},
		"/api/models/llama/check":      map[string]bool{"installed": true},
		"/api/memory/enabled":          map[string]bool{"enabled": true},
		"/api/models/embedding/status": map[string]any{"running": true, "model_name": "nomic", "port": 8082},
	}
}

func healthyEnv() doctorEnv {
	return doctorEnv{
		port:     8090,
		cfg:      config.Default(),
		free:     func(string) (uint64, error) { return 50e9, nil },
		portBusy: func(port int) bool { return port == 8081 || port == 8082 },
	}
}

func doctorText(t *testing.T, c *replcli.Client, env doctorEnv) (string, int) {
	t.Helper()
	var out bytes.Buffer
	code := printDoctor(&out, runDoctorChecks(context.Background(), c, env))
	return out.String(), code
}

func TestDoctor_EverythingFine(t *testing.T) {
	got, code := doctorText(t, doctorServer(t, healthyAnswers()), healthyEnv())
	if code != 0 || !strings.Contains(got, "Everything is fine.") || strings.Contains(got, "→") {
		t.Errorf("exit %d:\n%s", code, got)
	}
	for _, want := range []string{"Running on port 8090, 5.3.0", "running: qwen3", "50.0 GB free"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
}

func TestDoctor_NamesTheProblemAndTheWayOut(t *testing.T) {
	cases := []struct {
		name   string
		change func(answers map[string]any, env *doctorEnv)
		want   []string
		code   int
	}{
		{"no model at all", func(a map[string]any, _ *doctorEnv) {
			a["/api/models/status"] = map[string]any{"running": false}
			a["/api/models/local"] = []any{}
		}, []string{"✗ Models", "memo provider add"}, 1},
		{"a refused key", func(a map[string]any, _ *doctorEnv) {
			a["/api/providers/active"] = map[string]string{"provider": "OpenAI"}
			a["/api/providers/model"] = map[string]any{"models": []any{}, "error": "openai: status 401: bad key"}
		}, []string{"✗ Provider", "OpenAI refused the key"}, 1},
		{"no engine, but a provider that works", func(a map[string]any, _ *doctorEnv) {
			a["/api/models/llama/check"] = map[string]bool{"installed": false}
			a["/api/providers/active"] = map[string]string{"provider": "OpenAI"}
			a["/api/providers/model"] = map[string]any{"models": []any{}, "current": "gpt-4o"}
		}, []string{"✓ Engine", "OpenAI accepted the key (model: gpt-4o)"}, 0},
		{"memory without its model", func(a map[string]any, _ *doctorEnv) {
			a["/api/models/embedding/status"] = map[string]any{"running": false}
		}, []string{"! Memory", "/embedding", "8082", "memo config set llama.embedding_port"}, 0},
		{"a full disk", func(_ map[string]any, env *doctorEnv) {
			env.free = func(string) (uint64, error) { return 2e8, nil }
		}, []string{"✗ Disk", "Make room"}, 1},
		{"broken settings", func(_ map[string]any, env *doctorEnv) {
			env.cfgErr = errors.New("yaml: line 3")
		}, []string{"✗ Settings", "yaml: line 3"}, 1},
	}
	for _, c := range cases {
		answers, env := healthyAnswers(), healthyEnv()
		c.change(answers, &env)
		got, code := doctorText(t, doctorServer(t, answers), env)
		if code != c.code {
			t.Errorf("%s: exit %d, want %d", c.name, code, c.code)
		}
		for _, want := range c.want {
			if !strings.Contains(got, want) {
				t.Errorf("%s: missing %q in:\n%s", c.name, want, got)
			}
		}
	}
}

func TestDoctor_WhenNothingRuns(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c := replcli.NewClient(srv.URL)
	srv.Close()
	env := healthyEnv()
	env.portBusy = func(int) bool { return false }
	got, code := doctorText(t, c, env)
	if code != 1 || !strings.Contains(got, "Not running on port 8090") || !strings.Contains(got, "memo service restart") || !strings.Contains(got, "✓ Disk") {
		t.Errorf("exit %d:\n%s", code, got)
	}
}

func TestReadConfigOnly_ChangesNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if cfg, err := readConfigOnly(path); err != nil || cfg.Llama.Port != config.Default().Llama.Port {
		t.Errorf("no file yet: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("looking must not create the settings file")
	}
	if err := os.WriteFile(path, []byte("llama: [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readConfigOnly(path); err == nil {
		t.Error("a broken file was not noticed")
	}
}
