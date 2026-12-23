package replcli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// newModelsTestServer wires up the model/embedding/provider endpoints
// commands.go calls, backed by a fixed model list.
func newModelsTestServer(t *testing.T) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var starts []map[string]any

	mux := http.NewServeMux()
	mux.HandleFunc("/api/models/local", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]LocalModel{
			{Filename: "llama-chat.gguf", Path: "/models/llama-chat.gguf", IsEmbedding: false},
			{Filename: "bge-embed.gguf", Path: "/models/bge-embed.gguf", IsEmbedding: true},
		})
	})
	mux.HandleFunc("/api/models/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ModelStatus{Running: false})
	})
	mux.HandleFunc("/api/models/embedding/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ModelStatus{Running: false})
	})
	mux.HandleFunc("/api/models/start", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		body["_endpoint"] = "start"
		starts = append(starts, body)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	mux.HandleFunc("/api/models/embedding/start", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		body["_endpoint"] = "embedding_start"
		starts = append(starts, body)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	mux.HandleFunc("/api/providers", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode([]ProviderConfig{})
			return
		}
		body := map[string]any{}
		json.NewDecoder(r.Body).Decode(&body)
		body["_endpoint"] = "providers"
		starts = append(starts, body)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	mux.HandleFunc("/api/providers/active", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]string{"provider": ""})
			return
		}
		body := map[string]any{}
		json.NewDecoder(r.Body).Decode(&body)
		body["_endpoint"] = "providers_active"
		starts = append(starts, body)
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})

	return httptest.NewServer(mux), &starts
}

func newTestSession(t *testing.T, srv *httptest.Server) (*session, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	s := &session{
		client:  NewClient(srv.URL),
		ctx:     context.Background(),
		out:     &out,
		scanner: bufio.NewScanner(strings.NewReader("")),
	}
	return s, &out
}

// tt, not t: this package's own l10n helper is a function named
// t(key string) string, and a parameter named t would shadow it for the
// whole test body (see l10n_test.go's note).
func TestCmdUpdate_DeclineDoesNotRunAnything(tt *testing.T) {
	srv, _ := newModelsTestServer(tt)
	defer srv.Close()
	var out bytes.Buffer
	s := &session{
		client:  NewClient(srv.URL),
		ctx:     context.Background(),
		out:     &out,
		scanner: bufio.NewScanner(strings.NewReader("n\n")),
	}

	s.cmdUpdate()

	got := out.String()
	if !strings.Contains(got, "data.memocpp.com") {
		tt.Errorf("cmdUpdate should show the exact command before asking, got:\n%s", got)
	}
	if !strings.Contains(got, t("cancelled_dot")) {
		tt.Errorf("declining should print the cancelled message, got:\n%s", got)
	}
	if strings.Contains(got, t("update_running")) || strings.Contains(got, t("update_done")) {
		tt.Errorf("declining must not run or report success, got:\n%s", got)
	}
}

func TestCmdUpdate_EOFDoesNotRunAnything(tt *testing.T) {
	srv, _ := newModelsTestServer(tt)
	defer srv.Close()
	var out bytes.Buffer
	s := &session{
		client:  NewClient(srv.URL),
		ctx:     context.Background(),
		out:     &out,
		scanner: bufio.NewScanner(strings.NewReader("")), // EOF, no answer at all
	}

	s.cmdUpdate()

	if strings.Contains(out.String(), t("update_running")) {
		tt.Errorf("no answer (EOF) must not run the update, got:\n%s", out.String())
	}
}

func TestHandleCommand_Help(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/help")

	if !strings.Contains(out.String(), "/models") || !strings.Contains(out.String(), "/connect") {
		t.Errorf("help text missing expected commands, got:\n%s", out.String())
	}
}

func TestHandleCommand_BareSlash_AliasesHelp(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/")

	if !strings.Contains(out.String(), "/models") || !strings.Contains(out.String(), "/connect") {
		t.Errorf("bare / should show the command list, got:\n%s", out.String())
	}
}

func TestHandleCommand_Models(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/models")

	got := out.String()
	if !strings.Contains(got, "llama-chat.gguf") || !strings.Contains(got, "bge-embed.gguf") {
		t.Errorf("models list missing local entries, got:\n%s", got)
	}
	if !strings.Contains(got, "Hiç sağlayıcı yapılandırılmamış") {
		t.Errorf("expected empty-providers message, got:\n%s", got)
	}
}

func TestHandleCommand_Models_ShowsProviders(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/models/local", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]LocalModel{})
	})
	mux.HandleFunc("/api/models/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ModelStatus{})
	})
	mux.HandleFunc("/api/models/embedding/status", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(ModelStatus{})
	})
	mux.HandleFunc("/api/providers", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]ProviderConfig{
			{Type: "openai", Name: "openai", Model: "gpt-4o", Enabled: true},
			{Type: "custom", Name: "cli", Model: "llama-3", Enabled: true},
		})
	})
	mux.HandleFunc("/api/providers/active", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"provider": "cli"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.handleCommand("/models")

	got := out.String()
	if !strings.Contains(got, "openai") || !strings.Contains(got, "gpt-4o") {
		t.Errorf("missing openai provider, got:\n%s", got)
	}
	if !strings.Contains(got, "cli") || !strings.Contains(got, "llama-3") {
		t.Errorf("missing cli provider, got:\n%s", got)
	}
}

func TestHandleCommand_Model_StartsMatchingChatModel(t *testing.T) {
	srv, starts := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/model chat")

	if !strings.Contains(out.String(), "başlatıldı") {
		t.Errorf("expected success message, got:\n%s", out.String())
	}
	if len(*starts) != 1 || (*starts)[0]["path"] != "/models/llama-chat.gguf" {
		t.Errorf("got starts %+v", *starts)
	}
}

func TestHandleCommand_Model_NoMatch(t *testing.T) {
	srv, starts := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/model nonexistent")

	if !strings.Contains(out.String(), "bulunamadı") {
		t.Errorf("expected not-found message, got:\n%s", out.String())
	}
	if len(*starts) != 0 {
		t.Errorf("expected no start call, got %+v", *starts)
	}
}

func TestHandleCommand_Embedding_DefaultsToFirstEmbeddingModel(t *testing.T) {
	srv, starts := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/embedding")

	if !strings.Contains(out.String(), "başlatıldı") {
		t.Errorf("expected success message, got:\n%s", out.String())
	}
	if len(*starts) != 1 || (*starts)[0]["path"] != "/models/bge-embed.gguf" {
		t.Errorf("got starts %+v", *starts)
	}
}

func TestHandleCommand_Connect(t *testing.T) {
	srv, starts := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/connect http://example.com/v1 sk-test gpt-4")

	if !strings.Contains(out.String(), "bağlanıldı") {
		t.Errorf("expected success message, got:\n%s", out.String())
	}
	if len(*starts) != 2 {
		t.Fatalf("expected 2 calls (providers + providers/active), got %d: %+v", len(*starts), *starts)
	}
	if (*starts)[0]["base_url"] != "http://example.com/v1" || (*starts)[0]["model"] != "gpt-4" {
		t.Errorf("providers call got %+v", (*starts)[0])
	}
	if (*starts)[1]["provider"] != "cli" {
		t.Errorf("providers/active call got %+v", (*starts)[1])
	}
}

func TestHandleCommand_Connect_MissingArgs(t *testing.T) {
	srv, starts := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/connect http://example.com/v1")

	if !strings.Contains(out.String(), "Kullanım") {
		t.Errorf("expected usage message, got:\n%s", out.String())
	}
	if len(*starts) != 0 {
		t.Errorf("expected no calls, got %+v", *starts)
	}
}

// newActiveProviderTestServer is a minimal stand-in for the single endpoint
// TestHandleCommand_Disconnect* needs: GET /api/providers/active answers
// with active (settable by the test before calling handleCommand), and PUT
// records the value it was set to. refreshLiveStatus (called at the end of
// cmdDisconnect) is a no-op in tests since session.ed is nil, so nothing
// else needs to be mocked here.
func newActiveProviderTestServer(t *testing.T, active string) (*httptest.Server, *[]string) {
	t.Helper()
	var puts []string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/providers/active", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]string{"provider": active})
			return
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		puts = append(puts, body["provider"])
		json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
	})
	return httptest.NewServer(mux), &puts
}

// TestHandleCommand_Disconnect_ClearsActiveProvider is the regression test
// for the "GUI sets a CLI provider (Claude Code CLI / Codex CLI) active,
// replcli silently inherits it with no way back" finding: activeProviderName
// is process-wide, not per-client, and neither /model (only starts a local
// model) nor /clear (only replaces the current chat) ever touch it — /model
// starting a local model doesn't even help, since the routing priority
// (Orchestra -> external provider -> local model) means an active external
// provider wins regardless. /disconnect must clear it back to "".
func TestHandleCommand_Disconnect_ClearsActiveProvider(t *testing.T) {
	srv, puts := newActiveProviderTestServer(t, "Claude Code")
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/disconnect")

	if len(*puts) != 1 || (*puts)[0] != "" {
		t.Fatalf("expected exactly one PUT with provider=\"\", got %+v", *puts)
	}
	if !strings.Contains(out.String(), "Claude Code") {
		t.Errorf("expected confirmation naming the disconnected provider, got:\n%s", out.String())
	}
}

// TestHandleCommand_Disconnect_NoneActive covers the no-op path: nothing to
// disconnect must not fire a PUT at all, just report there was nothing to do.
func TestHandleCommand_Disconnect_NoneActive(t *testing.T) {
	srv, puts := newActiveProviderTestServer(t, "")
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/disconnect")

	if len(*puts) != 0 {
		t.Errorf("expected no PUT calls when no provider is active, got %+v", *puts)
	}
	if out.String() == "" {
		t.Error("expected some feedback even when there's nothing to disconnect")
	}
}

// webBackend answers every request with 500 and records it: /web must be a
// purely local, per-session switch, so it must not call the backend at all.
func webBackend(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	return srv, &calls
}

// TestHandleCommand_Web_TurnsOnAndOff: /web on|off is this session's own
// setting (sent with each request). The desktop app's web-search toggle is
// global, and writing it from here overrode a concurrent desktop user's choice.
func TestHandleCommand_Web_TurnsOnAndOff(t *testing.T) {
	srv, calls := webBackend(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.webTools = true

	s.handleCommand("/web off")
	if s.webTools {
		t.Fatal("/web off did not turn the session's web tools off")
	}
	if !strings.Contains(out.String(), "kapat") {
		t.Errorf("expected an off confirmation, got:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/web on")
	if !s.webTools {
		t.Fatal("/web on did not turn the session's web tools on")
	}
	if !strings.Contains(out.String(), "aç") {
		t.Errorf("expected an on confirmation, got:\n%s", out.String())
	}
	if len(*calls) != 0 {
		t.Errorf("/web must not call the backend, got %v", *calls)
	}
}

// TestHandleCommand_Web_NoArgsReportsStatus: a bare /web reports the session's
// state, again without touching the backend.
func TestHandleCommand_Web_NoArgsReportsStatus(t *testing.T) {
	srv, calls := webBackend(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.webTools = true

	s.handleCommand("/web")
	if !strings.Contains(out.String(), "açık") {
		t.Errorf("expected status output reporting 'on', got:\n%s", out.String())
	}
	out.Reset()
	s.webTools = false
	s.handleCommand("/web")
	if !strings.Contains(out.String(), "kapalı") {
		t.Errorf("expected status output reporting 'off', got:\n%s", out.String())
	}
	if len(*calls) != 0 {
		t.Errorf("a status check must not call the backend, got %v", *calls)
	}
}

// TestHandleCommand_Web_UnknownArg rejects anything other than on/off
// instead of silently doing nothing.
func TestHandleCommand_Web_UnknownArg(t *testing.T) {
	srv, calls := webBackend(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.webTools = true

	s.handleCommand("/web maybe")

	if !s.webTools || len(*calls) != 0 {
		t.Errorf("an invalid argument must change nothing (webTools=%v, calls=%v)", s.webTools, *calls)
	}
	if !strings.Contains(out.String(), "Kullanım") {
		t.Errorf("expected a usage message, got:\n%s", out.String())
	}
}

func TestHandleCommand_Unknown(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/frobnicate")

	if !strings.Contains(out.String(), "Bilinmeyen komut") {
		t.Errorf("expected unknown-command message, got:\n%s", out.String())
	}
}

func TestHandleCommand_Exit_ReturnsFalseForNormalCommands(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, _ := newTestSession(t, srv)

	if exit := s.handleCommand("/help"); exit {
		t.Error("/help should never signal exit")
	}
}

func TestHandleCommand_Gui_MissingBinary(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	// No memo_flutter binary sits next to the test binary, so this must
	// report a clear error instead of panicking or hanging.
	s.handleCommand("/gui")

	if !strings.Contains(out.String(), "GUI bulunamadı") {
		t.Errorf("expected GUI-not-found message, got:\n%s", out.String())
	}
}

func TestHandleCommand_Clear(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/agent/chat", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"id": "chat-new"})
	})
	mux.HandleFunc("/api/chats/switch", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/agent/enabled", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.projectPath = "/tmp/project"
	s.chatID = "chat-old"

	s.handleCommand("/clear")

	if s.chatID != "chat-new" {
		t.Errorf("chatID = %q, want chat-new", s.chatID)
	}
	if !strings.Contains(out.String(), "temizlendi") {
		t.Errorf("expected confirmation message, got:\n%s", out.String())
	}
}

// TestCmdTheme_Bare_ReportsCurrent covers /theme with no argument: it must
// report the active theme, not guess or silently do nothing.
func TestCmdTheme_Bare_ReportsCurrent(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.theme = themeClaudeCode

	s.cmdTheme(nil)

	if !strings.Contains(out.String(), "claude-code") {
		t.Errorf("cmdTheme(nil) output = %q, want it to mention the current theme (claude-code)", out.String())
	}
	if s.theme != themeClaudeCode {
		t.Errorf("s.theme = %q after bare /theme, want unchanged (claude-code)", s.theme)
	}
}

// TestCmdTheme_Switches is a regression test: cmdTheme also calls the real
// saveTheme (side effect on disk, redirected to a throwaway temp dir by
// TestMain in theme_test.go) — deliberately not asserted on here, since
// saveTheme's own correctness is already covered by TestThemePersistence
// and two tests both asserting on that one shared file would race over
// which ran last. This test only checks the in-memory state cmdTheme is
// actually responsible for.
func TestCmdTheme_Switches(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.theme = themeDefault

	s.handleCommand("/theme claude-code")

	if s.theme != themeClaudeCode {
		t.Errorf("s.theme = %q after /theme claude-code, want claude-code", s.theme)
	}
	if !strings.Contains(out.String(), "claude-code") {
		t.Errorf("cmdTheme output = %q, want confirmation mentioning claude-code", out.String())
	}
}

// TestCmdTheme_LegacyArgumentAliases guards backward compatibility: "g" and
// "classic" (the theme names before this rename) must keep working as
// arguments, matching parseTheme's legacy-alias handling — otherwise a
// script or muscle-memory habit from before the rename would silently stop
// working instead of erroring loudly.
func TestCmdTheme_LegacyArgumentAliases(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, _ := newTestSession(t, srv)

	s.handleCommand("/theme classic")
	if s.theme != themeClaudeCode {
		t.Errorf(`s.theme = %q after /theme classic (legacy alias), want claude-code`, s.theme)
	}

	s.handleCommand("/theme g")
	if s.theme != themeDefault {
		t.Errorf(`s.theme = %q after /theme g (legacy alias), want default`, s.theme)
	}
}

// TestCmdTheme_UnknownArgument_LeavesThemeUnchanged guards the parseTheme
// failure path: an unrecognized argument must not silently switch to
// something, and must not lose the current theme.
func TestCmdTheme_UnknownArgument_LeavesThemeUnchanged(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.theme = themeDefault

	s.handleCommand("/theme dark")

	if s.theme != themeDefault {
		t.Errorf("s.theme = %q after unknown /theme argument, want unchanged (default)", s.theme)
	}
	if !strings.Contains(out.String(), "dark") {
		t.Errorf("cmdTheme output = %q, want it to echo the unrecognized argument", out.String())
	}
}

// TestPickTheme_ArrowSelection_SwitchesTheme covers the arrow-key picker
// path: Down once from the default selection (index 0, "default") lands on
// "claude-code" (index 1), Enter applies it — the whole point being the
// user never has to type a theme's name.
func TestPickTheme_ArrowSelection_SwitchesTheme(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	var out bytes.Buffer
	s := &session{
		client:  NewClient(srv.URL),
		ctx:     context.Background(),
		out:     &out,
		scanner: bufio.NewScanner(strings.NewReader("")),
		keys:    keysFrom("\x1b[B\r"),
		theme:   themeDefault,
	}

	s.pickTheme()

	if s.theme != themeClaudeCode {
		t.Errorf("s.theme = %q after picking the second entry, want claude-code", s.theme)
	}
}

// TestPickTheme_NoKeys_ReportsCurrent covers piped/non-terminal input
// (s.keys nil, as with newTestSession) — there's no keyboard to drive a
// picker, so it must fall back to reporting the current theme instead of
// silently doing nothing (which is what selectFromMenu's own -1-on-nil-keys
// return would otherwise look like — indistinguishable from a real Esc
// cancellation).
func TestPickTheme_NoKeys_ReportsCurrent(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)
	s.theme = themeDefault

	s.pickTheme()

	if !strings.Contains(out.String(), "default") {
		t.Errorf("pickTheme() with no keys, output = %q, want it to report the current theme", out.String())
	}
}

// TestHandleCommand_Session_List_ShowsCodingChatsOnly: the terminal client is
// for coding. /session lists the project chats (the ones the REPL and the
// desktop app's Code Mode make, whichever client started them) and leaves plain
// conversations to the desktop app.
func TestHandleCommand_Session_List_ShowsCodingChatsOnly(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]SessionInfo{
			{ID: "chat-a", Title: "Sohbet A", ProjectPath: "/tmp/project", UpdatedAt: "2026-01-02 10:00", MsgCount: 4},
			{ID: "chat-b", Title: "Sohbet B", ProjectPath: "/tmp/other", UpdatedAt: "2026-01-01 10:00", MsgCount: 1},
			{ID: "chat-c", Title: "Sohbet C (GUI)", ProjectPath: "", UpdatedAt: "2026-01-03 10:00", MsgCount: 3},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.projectPath = "/tmp/project"

	s.handleCommand("/session list")

	got := out.String()
	for _, title := range []string{"Sohbet A", "Sohbet B"} {
		if !strings.Contains(got, title) {
			t.Errorf("expected project chat %q in list, got:\n%s", title, got)
		}
	}
	if strings.Contains(got, "Sohbet C (GUI)") {
		t.Errorf("a plain (no project) chat must not be listed in the coding client:\n%s", got)
	}
}

func TestHandleCommand_Session_SwitchByNumber(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]SessionInfo{
			{ID: "chat-a", Title: "Sohbet A", ProjectPath: "/tmp/project"},
		})
	})
	mux.HandleFunc("/api/chats/switch", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/agent/enabled", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	})
	mux.HandleFunc("/api/messages", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]ChatMessage{})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, _ := newTestSession(t, srv)
	s.projectPath = "/tmp/project"

	s.handleCommand("/session 1")

	if s.chatID != "chat-a" {
		t.Errorf("chatID = %q, want chat-a", s.chatID)
	}
}

func TestHandleCommand_Session_SwitchByName_NoMatch(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/chats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode([]SessionInfo{
			{ID: "chat-a", Title: "Sohbet A", ProjectPath: "/tmp/project"},
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.projectPath = "/tmp/project"

	s.handleCommand("/session bilinmeyen-sohbet")

	if !strings.Contains(out.String(), "bulunamadı") {
		t.Errorf("expected not-found message, got:\n%s", out.String())
	}
	if s.chatID != "" {
		t.Errorf("chatID should remain unset, got %q", s.chatID)
	}
}

func TestHandleCommand_Remote_AlreadyRunning(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/remote-access", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(RemoteStatus{
			Running: true, NgrokMode: true, NgrokToken: "tok", NgrokURL: "https://abc123.ngrok.io",
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.handleCommand("/remote")

	got := out.String()
	if !strings.Contains(got, "https://abc123.ngrok.io") {
		t.Errorf("expected existing ngrok URL, got:\n%s", got)
	}
	if !strings.Contains(got, "erişebilir") {
		t.Errorf("expected exposure warning, got:\n%s", got)
	}
}

func TestHandleCommand_Remote_StartsWithExistingToken(t *testing.T) {
	var putBody map[string]any
	var getCalls int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/remote-access", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			json.NewDecoder(r.Body).Decode(&putBody)
			json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
			return
		}
		getCalls++
		if getCalls == 1 {
			// Initial status check: not running yet, but token already saved.
			json.NewEncoder(w).Encode(RemoteStatus{NgrokToken: "saved-token"})
			return
		}
		// First poll after StartNgrok already reports the tunnel as live.
		json.NewEncoder(w).Encode(RemoteStatus{
			Running: true, NgrokMode: true, NgrokToken: "saved-token", NgrokURL: "https://xyz789.ngrok.io",
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(t, srv)
	s.handleCommand("/remote")

	got := out.String()
	if !strings.Contains(got, "https://xyz789.ngrok.io") {
		t.Errorf("expected new ngrok URL, got:\n%s", got)
	}
	if putBody["ngrok_token"] != "saved-token" {
		t.Errorf("expected saved token to be reused without prompting, got PUT body %+v", putBody)
	}
	if putBody["ngrok_mode"] != true {
		t.Errorf("expected ngrok_mode true, got %+v", putBody)
	}
}

func TestHandleCommand_Remote_PromptsForMissingToken(t *testing.T) {
	var putBody map[string]any
	var getCalls int
	mux := http.NewServeMux()
	mux.HandleFunc("/api/remote-access", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			json.NewDecoder(r.Body).Decode(&putBody)
			json.NewEncoder(w).Encode(map[string]string{"ok": "true"})
			return
		}
		getCalls++
		if getCalls == 1 {
			json.NewEncoder(w).Encode(RemoteStatus{}) // no token configured yet
			return
		}
		json.NewEncoder(w).Encode(RemoteStatus{
			Running: true, NgrokMode: true, NgrokURL: "https://fresh.ngrok.io",
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	var out bytes.Buffer
	s := &session{
		client:  NewClient(srv.URL),
		ctx:     context.Background(),
		out:     &out,
		scanner: bufio.NewScanner(strings.NewReader("typed-token-123\n")),
	}
	s.handleCommand("/remote")

	got := out.String()
	if !strings.Contains(got, "https://fresh.ngrok.io") {
		t.Errorf("expected new ngrok URL, got:\n%s", got)
	}
	if putBody["ngrok_token"] != "typed-token-123" {
		t.Errorf("expected typed token to be sent, got PUT body %+v", putBody)
	}
}

// TestHandleCommand_ModelDownload_RedirectsToGui checks that /model-download
// no longer runs any in-terminal search — it just points the user at the GUI
// (which reports its own "not found" here, same as TestHandleCommand_Gui_MissingBinary,
// since no memo_flutter binary sits next to the test binary).
func TestHandleCommand_ModelDownload_RedirectsToGui(t *testing.T) {
	srv, _ := newModelsTestServer(t)
	defer srv.Close()
	s, out := newTestSession(t, srv)

	s.handleCommand("/model-download nonexistent-model-xyz")

	got := out.String()
	if !strings.Contains(got, "masaüstü uygulamasından") {
		t.Errorf("expected redirect-to-GUI message, got:\n%s", got)
	}
	if !strings.Contains(got, "GUI bulunamadı") {
		t.Errorf("expected cmdGui's own not-found message, got:\n%s", got)
	}
}

func TestGuiSearchDirs(t *testing.T) {
	got := guiSearchDirs("/home/user/.memo/bin/memo")
	want := []string{"/home/user/.memo/bin", "/home/user/.memo"}
	if len(got) != len(want) {
		t.Fatalf("guiSearchDirs() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("guiSearchDirs()[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestGuiSearchDirs_RootDoesNotRepeat(t *testing.T) {
	if got := guiBinaryNameFor("darwin"); got != "Memo.app/Contents/MacOS/Memo" {
		t.Errorf("guiBinaryNameFor(darwin) = %q, not what build-macos.yml ships", got)
	}
	got := guiSearchDirs("/memo")
	if len(got) != 1 || got[0] != "/" {
		t.Errorf("guiSearchDirs(%q) = %v, want [\"/\"]", "/memo", got)
	}
}

func TestHandleCommand_MailAndTwin(tt *testing.T) {
	var approvedID string
	var savedMode string
	mux := http.NewServeMux()
	mux.HandleFunc("/api/mail/accounts", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"accounts": []map[string]any{
				{"id": "acct-1", "email": "owner@example.com"},
			},
		})
	})
	mux.HandleFunc("/api/mail/stats", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"total_evaluated": 5, "dropped_marketing": 1, "indexed_in_rag": 2, "security_blocked": 0})
	})
	mux.HandleFunc("/api/mail/inbox", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"total": 1,
			"messages": []map[string]any{
				{"seq_num": 12, "subject": "Proje Raporu", "from": "ali@example.com", "date": "2026-11-03", "seen": false},
			},
		})
	})
	mux.HandleFunc("/api/mail/message", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"seq_num":   12,
			"subject":   "Proje Raporu",
			"from":      "ali@example.com",
			"date":      "2026-11-03",
			"text_body": "Merhaba, rapor ektedir.",
			"attachments": []map[string]any{
				{"part_id": "2", "filename": "rapor.txt", "content_type": "text/plain", "size": 128},
			},
		})
	})
	mux.HandleFunc("/api/twin/state", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"contacts": []map[string]any{
				{"id": "c1", "name": "Ali", "autonomy_policy": "draft_only"},
			},
			"actions": []map[string]any{
				{"id": "act-99998888", "approval_code": 7, "channel": "mail", "recipient": "ali@example.com", "state": "pending", "body": "Teşekkürler, aldım."},
			},
			"commitments": []map[string]any{
				{"id": "p1", "kind": "my_promise", "contact_name": "Ali", "summary": "Yarın dönüş yap", "age_hours": 4},
			},
			"audit_log": []map[string]any{
				{"id": 1, "action": "draft_queued", "contact_id": "c1", "at": "2026-11-03T12:00:00Z"},
			},
			"preferences": map[string]any{
				"timezone":   "UTC",
				"work_start": "09:00",
				"work_end":   "18:00",
				"autonomy": map[string]any{
					"enabled": true,
					"mode":    "draft_only",
				},
			},
		})
	})
	mux.HandleFunc("/api/twin/approve_action", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		approvedID = body["id"]
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/twin/preferences", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if aut, ok := body["autonomy"].(map[string]any); ok {
			savedMode, _ = aut["mode"].(string)
		}
		json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	s, out := newTestSession(tt, srv)
	s.handleCommand("/mail")
	if !strings.Contains(out.String(), "owner@example.com") || !strings.Contains(out.String(), "Proje Raporu") {
		tt.Fatalf("unexpected /mail output:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/mail read 12")
	if !strings.Contains(out.String(), "Merhaba, rapor ektedir.") || !strings.Contains(out.String(), "rapor.txt") {
		tt.Fatalf("unexpected /mail read output:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/twin")
	if !strings.Contains(out.String(), "#7") || !strings.Contains(out.String(), "Teşekkürler, aldım.") {
		tt.Fatalf("unexpected /twin output:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/twin commitments")
	if !strings.Contains(out.String(), "Yarın dönüş yap") {
		tt.Fatalf("unexpected /twin commitments output:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/twin audit")
	if !strings.Contains(out.String(), "draft_queued") {
		tt.Fatalf("unexpected /twin audit output:\n%s", out.String())
	}

	out.Reset()
	s.handleCommand("/twin approve #7")
	if approvedID != "act-99998888" {
		tt.Fatalf("expected #7 to resolve to act-99998888, got %q (out: %s)", approvedID, out.String())
	}

	out.Reset()
	s.handleCommand("/twin mode full_auto")
	if savedMode != "full_auto" {
		tt.Fatalf("expected savedMode=full_auto, got %q", savedMode)
	}
}
