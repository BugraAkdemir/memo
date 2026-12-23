package agent

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"memo/internal/osbridge"
)

// fakeSysd answers like Hale's system service: answers are taken one after the
// other from script, the last one repeats.
type fakeSysd struct {
	mu     sync.Mutex
	script []osbridge.ActionResult
	got    []map[string]any
}

func (f *fakeSysd) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/execute", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.mu.Lock()
		defer f.mu.Unlock()
		f.got = append(f.got, req)
		res := f.script[0]
		if len(f.script) > 1 {
			f.script = f.script[1:]
		}
		_ = json.NewEncoder(w).Encode(res)
	})
	return mux
}

func osRegistry(t *testing.T, script ...osbridge.ActionResult) (*ToolRegistry, *fakeSysd) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "sysd.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSysd{script: script}
	srv := &http.Server{Handler: f.handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	t.Setenv("KORTEKS_OS_MODE", "1")
	t.Setenv("KORTEKS_SYSD_SOCKET", sock)
	return NewRegistry(), f
}

func callOSTool(t *testing.T, reg *ToolRegistry, ctx context.Context, name, args string) map[string]any {
	t.Helper()
	out, err := reg.Execute(ctx, name, json.RawMessage(args), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	var res map[string]any
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("answer %q: %v", out, err)
	}
	return res
}

func TestOSTools_OnlyInOSMode(t *testing.T) {
	reg, _ := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK})
	for _, name := range OSToolNames {
		def, ok := reg.Get(name)
		if !ok {
			t.Fatalf("%s is missing in OS mode", name)
		}
		var schema struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(def.Parameters, &schema); err != nil || schema.Properties["action"] == nil {
			t.Errorf("%s: bad schema: %v", name, err)
		}
	}
	t.Setenv("KORTEKS_OS_MODE", "")
	if _, ok := NewRegistry().Get(OSToolNames[0]); ok && !OSMode() {
		t.Error("system tools are offered on an ordinary computer")
	}
}

// What the service receives: no claim of approval, text values, the action not
// repeated inside args, and the person's own words.
func TestOSTools_Request(t *testing.T) {
	reg, f := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK, Output: "line"})
	ctx := WithAskedFor(context.Background(), "wifi sürekli kopuyor, bak bakalım")
	res := callOSTool(t, reg, ctx, "sys_systemd_manage", `{"action":"logs","unit":"NetworkManager.service","lines":50,"target_subvol":""}`)
	if res["status"] != "ok" || res["next"] != nil {
		t.Errorf("answer = %v", res)
	}
	got := f.got[0]
	args, _ := got["args"].(map[string]any)
	if got["action"] != "logs" || got["reason"] != "wifi sürekli kopuyor, bak bakalım" || got["approved"] != nil ||
		len(args) != 2 || args["lines"] != "50" || args["unit"] != "NetworkManager.service" {
		t.Errorf("request = %v", got)
	}

	long := WithAskedFor(context.Background(), strings.Repeat("ğ", 1000))
	callOSTool(t, reg, long, "sys_gpu_model_orchestrator", `{"action":"gpu_telemetry"}`)
	if r, _ := f.got[1]["reason"].(string); len([]rune(r)) != maxAskedFor || !strings.HasSuffix(r, "ğ…") {
		t.Errorf("quote has %d characters", len([]rune(r)))
	}
}

// The model is told what to do about every answer that is not a success, and
// waiting means sending the identical request again.
func TestOSTools_StatusesAreExplained(t *testing.T) {
	reg, f := osRegistry(t,
		osbridge.ActionResult{Status: osbridge.StatusPendingApproval, Ring: 1, SnapshotID: "01J"},
		osbridge.ActionResult{Status: osbridge.StatusRunning},
		osbridge.ActionResult{Status: osbridge.StatusDenied, Reason: "refused", Text: map[string]string{"tr": "Buna izin verilmedi.", "en": "This was not allowed."}},
		osbridge.ActionResult{Status: osbridge.StatusFailed},
		osbridge.ActionResult{Status: "something new"},
	)
	const restart = `{"action":"restart","unit":"bluetooth.service"}`
	first := WithAskedFor(context.Background(), "bluetooth'u yeniden başlat")
	later := WithAskedFor(context.Background(), "onayladım")

	pending := callOSTool(t, reg, first, "sys_systemd_manage", restart)
	if next, _ := pending["next"].(string); !strings.Contains(next, "Ctrl+Alt+Shift+Esc") || !strings.Contains(next, "same arguments") {
		t.Errorf("pending_approval: next = %q", next)
	}
	running := callOSTool(t, reg, later, "sys_systemd_manage", restart)
	if next, _ := running["next"].(string); !strings.Contains(next, "same arguments") {
		t.Errorf("running: next = %q", next)
	}
	denied := callOSTool(t, reg, later, "sys_systemd_manage", restart)
	if next, _ := denied["next"].(string); !strings.Contains(next, "do not look for another way") || denied["reason"] != "refused" {
		t.Errorf("denied = %v", denied)
	}
	if said, _ := denied["text"].(map[string]any); said["tr"] != "Buna izin verilmedi." || pending["text"] != nil {
		t.Errorf("the words for the person: %v, %v", denied["text"], pending["text"])
	}
	for i := 1; i < 3; i++ {
		a, _ := json.Marshal(f.got[0])
		b, _ := json.Marshal(f.got[i])
		if string(a) != string(b) {
			t.Errorf("request %d is not identical:\n%s\n%s", i, a, b)
		}
	}
	// Decided: the same action later is a new request with its own reason.
	failed := callOSTool(t, reg, later, "sys_systemd_manage", restart)
	if f.got[3]["reason"] != "onayladım" || failed["next"] == nil {
		t.Errorf("after the decision: request %v, answer %v", f.got[3], failed)
	}
	if odd := callOSTool(t, reg, later, "sys_systemd_manage", restart); odd["next"] != osNextUnknown {
		t.Errorf("unknown status = %v", odd)
	}
}

func TestOSTools_BadArguments(t *testing.T) {
	reg, f := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK})
	for _, args := range []string{`[]`, `{"unit":"x.service"}`, `{"action":"start","unit":["a","b"]}`} {
		if _, err := reg.Execute(context.Background(), "sys_systemd_manage", json.RawMessage(args), t.TempDir(), nil); err == nil {
			t.Errorf("%s was accepted", args)
		}
	}
	if len(f.got) != 0 {
		t.Errorf("the service was asked: %v", f.got)
	}
}

func TestOSTools_ServiceMissing(t *testing.T) {
	t.Setenv("KORTEKS_OS_MODE", "1")
	t.Setenv("KORTEKS_SYSD_SOCKET", filepath.Join(t.TempDir(), "missing.sock"))
	_, err := NewRegistry().Execute(context.Background(), "sys_systemd_manage", json.RawMessage(`{"action":"status","unit":"a.service"}`), t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), "nothing was done") {
		t.Errorf("err = %v", err)
	}
}

// The approval screen asks about system actions. Only an action with a free
// command asks in the chat as well.
func TestOSTools_AskOnlyOnce(t *testing.T) {
	reg, _ := osRegistry(t, osbridge.ActionResult{Status: osbridge.StatusOK})
	pm := NewPermissionManager(t.TempDir())
	for _, c := range []struct {
		tool, args string
		asks       bool
	}{
		{"sys_systemd_manage", `{"action":"restart","unit":"bluetooth.service"}`, false},
		{"sys_package_env", `{"action":"flatpak_install","app_id":"org.mozilla.firefox"}`, false},
		{"sys_btrfs_snapshot", `{"action":"rollback","snapshot_id":"1"}`, false},
		{"sys_package_env", `{"action":"distrobox_exec","name":"go","command":"go version"}`, true},
		{"sys_network_security", `{"action":"sandbox_run","command":"ls"}`, true},
	} {
		def, _ := reg.Get(c.tool)
		args := json.RawMessage(c.args)
		if got := pm.Check(c.tool, args, def.Danger(args)).NeedPrompt; got != c.asks {
			t.Errorf("%s %s asks in the chat: %v, want %v", c.tool, c.args, got, c.asks)
		}
	}
}
