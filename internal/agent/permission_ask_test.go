package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"memo/internal/agent/tools"
	"memo/internal/provider"
)

// permissionTurn runs one scripted turn and returns what the person saw, the
// messages the model got last, and the events.
func permissionTurn(t *testing.T, p *Pipeline, prov *recordingProvider, wait func(string, AgentEvent) (PermissionPolicy, error)) (text, toModel string, events []AgentEvent) {
	t.Helper()
	ch, err := p.RunStream(context.Background(), nil, "m", func(ev AgentEvent) { events = append(events, ev) }, wait)
	if err != nil {
		t.Fatalf("RunStream: %v", err)
	}
	for c := range ch {
		text += c.Content + c.Error
	}
	raw, _ := json.Marshal(prov.seen[len(prov.seen)-1])
	return text, string(raw), events
}

func commandPipeline(t *testing.T, dir, command string) (*Pipeline, *recordingProvider) {
	t.Helper()
	prov := &recordingProvider{responses: []provider.ChatResponse{
		{ToolCalls: []provider.ToolCall{mustToolCall(t, "c1", "run_command", map[string]string{"command": command})}},
		{Content: "all done"},
	}}
	return NewPipeline(NewRegistry(), NewPermissionManager(t.TempDir()), NewSandbox(DefaultSandboxConfig(dir)), prov, NewBackupManager(t.TempDir())), prov
}

func TestPermission_NoAnswerIsNotNow(t *testing.T) {
	dir := t.TempDir()
	p, prov := commandPipeline(t, dir, "echo hi > out.txt")
	text, toModel, events := permissionTurn(t, p, prov, func(string, AgentEvent) (PermissionPolicy, error) {
		return DenyOnce, ErrPermissionTimeout
	})
	if !strings.Contains(text, "all done") || strings.Contains(text, "cancelled") {
		t.Errorf("the turn did not end normally: %q", text)
	}
	if !strings.Contains(toModel, "did not answer the permission question") {
		t.Errorf("the model was not told that nobody answered: %s", toModel)
	}
	if _, err := os.Stat(filepath.Join(dir, "out.txt")); err == nil {
		t.Error("the command ran without an answer")
	}
	denied := false
	for _, ev := range events {
		denied = denied || ev.Type == EventPermissionDenied
	}
	if !denied {
		t.Error("no permission_denied event for the unanswered question")
	}
}

func TestPermission_BuildModeAsksBeforeLeavingOrWiping(t *testing.T) {
	for command, kind := range map[string]string{
		"cd .. && ls":    tools.RiskOutside,
		"(cd ..; ls)":    tools.RiskOutside,
		"cd":             tools.RiskOutside,
		"rm -rf sub":     tools.RiskDestructive,
		"echo ls | bash": tools.RiskOpaque,
		"echo hi":        "",

		"mkdir -p sub && cd sub && ls ..": "",
	} {
		p, prov := commandPipeline(t, t.TempDir(), command)
		p.codeSubMode = "build"
		var asked []AgentEvent
		permissionTurn(t, p, prov, func(_ string, ev AgentEvent) (PermissionPolicy, error) {
			asked = append(asked, ev)
			return DenyOnce, nil
		})
		if kind == "" {
			if len(asked) != 0 {
				t.Errorf("%q asked in build mode: %+v", command, asked[0])
			}
			continue
		}
		if len(asked) != 1 {
			t.Errorf("%q: %d questions, want 1", command, len(asked))
			continue
		}
		ev := asked[0]
		if ev.Risk != kind || ev.Cwd == "" || !strings.Contains(ev.Preview, command) || ev.WaitSecs == 0 {
			t.Errorf("%q: question = %+v, want risk %q, a folder and the command", command, ev, kind)
		}
	}
}

func TestPermission_ApprovedCommandMayLeaveTheProject(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "proj")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "neighbour.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, prov := commandPipeline(t, dir, "cd .. && ls")
	p.codeSubMode = "build"
	_, toModel, _ := permissionTurn(t, p, prov, func(string, AgentEvent) (PermissionPolicy, error) { return AllowOnce, nil })
	if !strings.Contains(toModel, "neighbour.txt") {
		t.Errorf("the approved command did not run: %s", toModel)
	}
}

func TestPermission_ImpossibleCallIsNotAskedAbout(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("x\nx\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	prov := &recordingProvider{responses: []provider.ChatResponse{
		{ToolCalls: []provider.ToolCall{mustToolCall(t, "e1", "edit_file", map[string]string{"path": "a.txt", "old_string": "x", "new_string": "y"})}},
		{Content: "all done"},
	}}
	p := NewPipeline(NewRegistry(), NewPermissionManager(t.TempDir()), NewSandbox(DefaultSandboxConfig(dir)), prov, NewBackupManager(t.TempDir()))
	_, toModel, _ := permissionTurn(t, p, prov, func(string, AgentEvent) (PermissionPolicy, error) {
		t.Error("asked about an edit that cannot work")
		return DenyOnce, nil
	})
	if !strings.Contains(toModel, "matches 2 places") {
		t.Errorf("the model did not learn why the edit failed: %s", toModel)
	}
}

func TestPermission_SessionYesDoesNotCoverLeaving(t *testing.T) {
	dir := t.TempDir()
	for command, asks := range map[string]bool{"echo hi": false, "cd .. && ls": true, "rm -r sub": true} {
		p, prov := commandPipeline(t, dir, command)
		p.permissions.HandleResponse("run_command", json.RawMessage(`{"command":"ls"}`), AllowSession, dir)
		asked := false
		permissionTurn(t, p, prov, func(string, AgentEvent) (PermissionPolicy, error) {
			asked = true
			return DenyOnce, nil
		})
		if asked != asks {
			t.Errorf("%q after a session-wide yes: asked=%v, want %v", command, asked, asks)
		}
	}
}

func TestPermissions_AlwaysAllowACommand(t *testing.T) {
	data := t.TempDir()
	pm := NewPermissionManager(data)
	call := func(command, cwd string) json.RawMessage {
		raw, _ := json.Marshal(tools.RunCommandArgs{Command: command, CWD: cwd})
		return raw
	}
	pm.HandleResponse("run_command", call("npm test", ""), AllowForever, "/work/a")
	pm.HandleResponse("run_command", call("rm -rf dist", ""), AllowForever, "/work/a")

	check := func(pm *PermissionManager) {
		t.Helper()
		for _, c := range []struct {
			command, cwd, root string
			allowed            bool
		}{
			{"npm test", "", "/work/a", true},
			{"npm test -- --watch=false", "", "/work/a", true},
			{"npm test", "web", "/work/a", true},
			{"npm testing", "", "/work/a", false},
			{"npm test && rm -rf src", "", "/work/a", false},
			{"npm test", "", "/work/b", false},
			{"npm install left-pad", "", "/work/a", false},
			{"rm -rf dist", "", "/work/a", true},
			{"rm -rf dist src", "", "/work/a", false},
			{"rm -rf dist", "src", "/work/a", false},
		} {
			res := pm.Check("run_command", call(c.command, c.cwd), Dangerous, c.root)
			if res.Allowed != c.allowed || res.NeedPrompt == c.allowed {
				t.Errorf("%q in %q of %s: allowed=%v prompt=%v, want allowed=%v", c.command, c.cwd, c.root, res.Allowed, res.NeedPrompt, c.allowed)
			}
		}
	}
	check(pm)
	check(NewPermissionManager(data)) // and after a restart

	list := pm.ListPermanent()
	if len(list) != 2 || list[0].Command != "npm test" || list[0].Project != "/work/a" {
		t.Fatalf("list for the settings page = %+v", list)
	}
	if err := pm.Revoke(list[0].ID); err != nil {
		t.Fatal(err)
	}
	if res := pm.Check("run_command", call("npm test", ""), Dangerous, "/work/a"); !res.NeedPrompt {
		t.Error("a revoked command still runs without a question")
	}
}

func TestPermissions_AlwaysAllowAToolStaysInItsProject(t *testing.T) {
	pm := NewPermissionManager(t.TempDir())
	args := json.RawMessage(`{"path":"a.txt","content":"x"}`)
	pm.HandleResponse("write_file", args, AllowForever, "/work/a")
	if res := pm.Check("write_file", args, Medium, "/work/a"); !res.Allowed {
		t.Error("not allowed in its own project")
	}
	if res := pm.Check("write_file", args, Medium, "/work/b"); !res.NeedPrompt {
		t.Error("allowed in another project")
	}
}

func TestPermission_AlwaysIsKeptToWhatWasOffered(t *testing.T) {
	for _, c := range []struct {
		tool string
		risk tools.CommandRisk
		want string
	}{
		{"run_command", tools.CommandRisk{}, "command"},
		{"run_command", tools.CommandRisk{Kind: tools.RiskOutside}, ""},
		{"write_file", tools.CommandRisk{}, "tool"},
		{"delete_file", tools.CommandRisk{}, ""},
		{"mail_send", tools.CommandRisk{}, ""},
		{"configure_provider", tools.CommandRisk{}, ""},
	} {
		if got := RememberScope(c.tool, c.risk); got != c.want {
			t.Errorf("RememberScope(%s, %q) = %q, want %q", c.tool, c.risk.Kind, got, c.want)
		}
	}
	if got := grantedPolicy(AllowForever, AgentEvent{}); got != AllowOnce {
		t.Errorf("an always that was not offered became %q", got)
	}
	if got := grantedPolicy(AllowForever, AgentEvent{Remember: "tool"}); got != AllowForever {
		t.Errorf("an offered always became %q", got)
	}
}

func TestPermission_StoredNeverBeatsAutoPermission(t *testing.T) {
	dir := t.TempDir()
	p, prov := commandPipeline(t, dir, "echo hi > out.txt")
	p.permissions.HandleResponse("run_command", json.RawMessage(`{"command":"echo hi > out.txt"}`), DenyForever, dir)
	p.autoPermission = true
	p.bypassPermissions = true
	permissionTurn(t, p, prov, nil)
	if _, err := os.Stat(filepath.Join(dir, "out.txt")); err == nil {
		t.Error("auto-permission ran a command the person had forbidden for good")
	}
}

func TestPermission_RefusalReasonReachesTheModel(t *testing.T) {
	p, prov := commandPipeline(t, t.TempDir(), "echo hi")
	p.denyReason = func(string) string { return "use the Makefile instead" }
	_, toModel, _ := permissionTurn(t, p, prov, func(string, AgentEvent) (PermissionPolicy, error) { return DenyOnce, nil })
	if !strings.Contains(toModel, "use the Makefile instead") {
		t.Errorf("the reason is missing: %s", toModel)
	}
}

// askExecutor starts a write_file call that asks, and returns the request id.
func askExecutor(t *testing.T, e *Executor, ctx context.Context) (reqID string, done chan error) {
	t.Helper()
	ids := make(chan string, 1)
	done = make(chan error, 1)
	go func() {
		_, err := e.ExecuteToolCall(ctx, "s", "write_file", json.RawMessage(`{"path":"a.txt","content":"x"}`), func(ev AgentEvent) {
			if ev.Type == EventPermissionRequest {
				ids <- ev.RequestID
			}
		})
		done <- err
	}()
	select {
	case reqID = <-ids:
	case <-time.After(5 * time.Second):
		t.Fatal("no permission_request event")
	}
	return reqID, done
}

func TestExecutor_SeenQuestionWaitsLonger(t *testing.T) {
	e := NewExecutor(t.TempDir(), nil, nil, nil)
	e.permWait = 500 * time.Millisecond
	waiting := make(chan bool, 4)
	ctx := WithPermissionPause(context.Background(), func(w bool) { waiting <- w })

	reqID, done := askExecutor(t, e, ctx)
	left, err := e.MarkPermissionSeen(reqID, true)
	if err != nil || left < 14*time.Minute {
		t.Fatalf("seen question waits %v (err %v), want about 15 minutes", left, err)
	}
	if again, _ := e.MarkPermissionSeen(reqID, false); again < 14*time.Minute {
		t.Errorf("hiding the window cut the time to %v", again)
	}
	select {
	case err := <-done:
		t.Fatalf("the question gave up although somebody is looking at it: %v", err)
	case <-time.After(time.Second):
	}
	if err := e.HandlePermissionResponse(reqID, "seen"); err == nil {
		t.Error("an unknown answer was accepted")
	}
	if err := e.HandlePermissionAnswer(reqID, DenyOnce, " not now "); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err == nil || !strings.Contains(err.Error(), "not now") {
		t.Errorf("refusal = %v, want the reason in it", err)
	}
	if first, second := <-waiting, <-waiting; !first || second {
		t.Errorf("pause hook got %v, %v; want true, false", first, second)
	}
	if _, err := e.MarkPermissionSeen(reqID, true); err == nil {
		t.Error("an answered question can still be prolonged")
	}
}

func TestExecutor_UnseenQuestionGivesUp(t *testing.T) {
	e := NewExecutor(t.TempDir(), nil, nil, nil)
	e.permWait = 50 * time.Millisecond
	_, done := askExecutor(t, e, context.Background())
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "did not answer") {
			t.Errorf("err = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
}
