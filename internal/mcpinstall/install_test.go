// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpinstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"memo/internal/mcpserver"
)

// env is an Installer that lives in a temporary folder, with a recorder in
// place of the agents' own commands: nothing here touches the user's setup.
type env struct {
	*Installer
	t       *testing.T
	have    []string // commands that exist
	cli     [][]string
	cliOut  string
	cliErr  error
	clients map[string]Client
	made    int
}

func newEnv(t *testing.T) *env {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, have: []string{"claude", "codex"}, clients: map[string]Client{}}
	e.Installer = &Installer{
		Home: home, ConfigHome: filepath.Join(home, ".config"), GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if slices.Contains(e.have, name) {
				return name, nil
			}
			return "", errors.New("not found")
		},
		Run: func(name string, args ...string) ([]byte, error) {
			e.cli = append(e.cli, append([]string{name}, args...))
			return []byte(e.cliOut), e.cliErr
		},
		Clients: e,
		Records: filepath.Join(root, "config", "mcp-installs.json"),
		Command: "/opt/memo/memo", Port: 8090, DataDir: filepath.Join(root, "data"),
	}
	return e
}

func (e *env) CreateClient(_ context.Context, name string, groups []string, scope string) (Client, string, error) {
	e.made++
	if groups == nil {
		groups = []string{"web", "memory"}
	}
	c := Client{ID: fmt.Sprintf("%s-%d", name, e.made), Groups: groups, Scope: scope}
	e.clients[c.ID] = c
	return c, "tok-" + c.ID, nil
}

func (e *env) DeleteClient(_ context.Context, id string) error {
	if _, ok := e.clients[id]; !ok {
		return errors.New("no MCP client")
	}
	delete(e.clients, id)
	return nil
}

func (e *env) ClientByID(_ context.Context, id string) (Client, bool, error) {
	c, ok := e.clients[id]
	return c, ok, nil
}

func (e *env) install(name string, o Options) Result {
	e.t.Helper()
	res, err := e.Install(context.Background(), name, o)
	if err != nil {
		e.t.Fatalf("install %s: %v", name, err)
	}
	return res
}

func (e *env) uninstall(names ...string) []Removed {
	e.t.Helper()
	out, err := e.Uninstall(context.Background(), names)
	if err != nil {
		e.t.Fatal(err)
	}
	return out
}

func (e *env) put(text string, path ...string) string {
	e.t.Helper()
	file := filepath.Join(append([]string{e.Home}, path...)...)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
		e.t.Fatal(err)
	}
	return file
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInstall_ClaudeCodeUsesItsOwnCommandAndTheSkill(t *testing.T) {
	e := newEnv(t)
	res := e.install("claude-code", Options{Skill: true})
	call := e.cli[0]
	if !slices.Equal(call[:6], []string{"claude", "mcp", "add-json", "--scope", "user", "memo"}) {
		t.Fatalf("claude call = %v", call)
	}
	var spec stdioEntry
	if err := json.Unmarshal([]byte(call[6]), &spec); err != nil {
		t.Fatal(err)
	}
	if spec.Type != "stdio" || spec.Command != "/opt/memo/memo" || !slices.Equal(spec.Args, []string{"mcp"}) ||
		spec.Env["MEMO_MCP_TOKEN"] != "tok-claude-code-1" || spec.Env["MEMO_DATA_DIR"] != e.DataDir {
		t.Fatalf("spec = %+v", spec)
	}
	if read(t, res.SkillFile) != mcpserver.AgentSkill {
		t.Fatal("the skill is not Memo's")
	}

	out := e.uninstall()
	if len(out) != 1 || out[0].Err != nil || len(out[0].Notes) != 0 {
		t.Fatalf("uninstall = %+v", out)
	}
	if last := e.cli[len(e.cli)-1]; !slices.Equal(last, []string{"claude", "mcp", "remove", "memo", "--scope", "user"}) {
		t.Fatalf("remove call = %v", last)
	}
	if exists(res.SkillFile) || len(e.clients) != 0 {
		t.Fatalf("left behind: skill %v, clients %v", exists(res.SkillFile), e.clients)
	}
	if recs, _ := e.Load(); len(recs) != 0 {
		t.Fatalf("records left: %+v", recs)
	}
}

func TestInstall_CodexGetsTokenAndPort(t *testing.T) {
	e := newEnv(t)
	e.Port = 18090
	res := e.install("codex", Options{})
	want := []string{"codex", "mcp", "add", "memo", "--env", "MEMO_DATA_DIR=" + e.DataDir, "--env", "MEMO_MCP_TOKEN=tok-codex-1", "--", "/opt/memo/memo", "mcp", "--port", "18090"}
	if !slices.Equal(e.cli[0], want) {
		t.Fatalf("codex call = %v", e.cli[0])
	}
	if res.SkillFile != "" || exists(filepath.Join(e.Home, ".agents")) {
		t.Fatal("skill written although not asked")
	}
}

func TestInstall_AFailedRegistrationLeavesNothingAndHidesTheToken(t *testing.T) {
	e := newEnv(t)
	e.cliErr, e.cliOut = errors.New("exit status 1"), "boom"
	_, err := e.Install(context.Background(), "codex", Options{Skill: true})
	if err == nil || strings.Contains(err.Error(), "tok-") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if recs, _ := e.Load(); len(recs) != 0 || len(e.clients) != 0 {
		t.Fatalf("left behind: %+v, %v", recs, e.clients)
	}
	e.have = nil
	if _, err := e.Install(context.Background(), "claude-code", Options{}); err == nil || !strings.Contains(err.Error(), "install Claude Code first") {
		t.Fatalf("without the command: %v", err)
	}
}

// Every file-based agent: the entry lands under the right key in the right
// file, everything else keeps its order and value, and uninstall puts the
// file back.
func TestInstall_FilesAreMergedAndPutBack(t *testing.T) {
	for _, tc := range []struct {
		agent, before string
		path          []string
		keys          []string
		want          string // part of the entry
	}{
		{"cursor", `{"mcpServers":{"b":{"url":"https://x"},"a":{"command":"y"}}}`, []string{".cursor", "mcp.json"}, []string{"mcpServers"}, `"type": "stdio"`},
		{"antigravity", `{"other":1,"mcpServers":{}}`, []string{".gemini", "config", "mcp_config.json"}, []string{"mcpServers"}, `"command": "/opt/memo/memo"`},
		{"vscode", `{"inputs":[],"servers":{}}`, []string{".config", "Code", "User", "mcp.json"}, []string{"servers"}, `"type": "stdio"`},
		{"gemini", `{"theme":"Dracula","big":12345678901234567890,"a":1.10}`, []string{".gemini", "settings.json"}, []string{"mcpServers"}, `"command": "/opt/memo/memo"`},
		{"windsurf", `{"mcpServers":{}}`, []string{".config", "devin", "mcp_config.json"}, []string{"mcpServers"}, `"command": "/opt/memo/memo"`},
		{"opencode", `{"mcp":{"x":{"type":"local"}},"model":"a/b"}`, []string{".config", "opencode", "opencode.json"}, []string{"mcp"}, `"enabled": true`},
		{"opencode", `{"mcp":{"servers":{}},"model":"a/b"}`, []string{".config", "opencode", "opencode.json"}, []string{"mcp", "servers"}, `"/opt/memo/memo",`},
		{"zed", `{"vim_mode":true,"context_servers":{"z":{"command":"z"}}}`, []string{".config", "zed", "settings.json"}, []string{"context_servers"}, `"command": "/opt/memo/memo"`},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			e := newEnv(t)
			before := string(indented(json.RawMessage(tc.before), []byte("{\n\t")))
			file := e.put(before, tc.path...)
			res := e.install(tc.agent, Options{})
			after := read(t, file)
			if res.Manual != nil || !hasObject(file, append(tc.keys, "memo")...) || !strings.Contains(after, tc.want) || !strings.Contains(after, "tok-") {
				t.Fatalf("%+v\n%s", res, after)
			}
			if st, err := os.Stat(file); err != nil || st.Mode().Perm() != 0o600 {
				t.Fatalf("a file with a token in it is readable for others: %v", st.Mode())
			}
			if read(t, file+".memo-backup") != before {
				t.Fatal("no copy of the file from before")
			}
			if out := e.uninstall(tc.agent); len(out) != 1 || out[0].Err != nil {
				t.Fatalf("uninstall = %+v", out)
			}
			if got := read(t, file); got != before {
				t.Fatalf("after uninstall:\n%s\nbefore:\n%s", got, before)
			}
			if exists(file + ".memo-backup") {
				t.Fatal("backup left behind")
			}
		})
	}
}

func TestInstall_AFileMemoCreatedGoesAway(t *testing.T) {
	e := newEnv(t)
	res := e.install("cursor", Options{})
	if res.ConfigFile != filepath.Join(e.Home, ".cursor", "mcp.json") {
		t.Fatalf("result = %+v", res)
	}
	e.uninstall()
	if exists(res.ConfigFile) {
		t.Fatalf("left behind: %s", read(t, res.ConfigFile))
	}
}

// Settings with comments, and a file no documentation describes, are shown
// and not written.
func TestInstall_WhatMemoCannotWriteIsShown(t *testing.T) {
	e := newEnv(t)
	const commented = "{\n  // my theme\n  \"theme\": \"One Dark\"\n}\n"
	file := e.put(commented, ".config", "zed", "settings.json")
	res := e.install("zed", Options{})
	if res.Manual == nil || res.Manual.File != file || !strings.Contains(res.Manual.Snippet, "context_servers") || !strings.Contains(res.Manual.Snippet, "tok-zed-1") {
		t.Fatalf("result = %+v", res)
	}
	if read(t, file) != commented {
		t.Fatal("a file with comments was changed")
	}
	out := e.uninstall("zed")
	if len(out) != 1 || out[0].Err != nil || len(out[0].Notes) != 1 || len(e.clients) != 0 {
		t.Fatalf("uninstall = %+v, clients %v", out, e.clients)
	}

	e.put("{}", ".codeium", "windsurf", "mcp_config.json")
	if res := e.install("windsurf", Options{}); res.Manual == nil || !strings.Contains(res.Manual.File, "windsurf") {
		t.Fatalf("windsurf = %+v", res)
	}
}

// Somebody removed Memo by hand, or the agent itself is gone: that used to
// block uninstall, and install said to uninstall first.
func TestUninstall_WhatIsGoneAlreadyIsNoError(t *testing.T) {
	e := newEnv(t)
	e.install("claude-code", Options{Skill: true})
	e.cliErr, e.cliOut = errors.New("exit status 1"), `No user-scoped MCP server found with name: memo`
	out := e.uninstall("claude-code")
	if len(out) != 1 || out[0].Err != nil || len(out[0].Notes) != 1 || len(e.clients) != 0 {
		t.Fatalf("uninstall = %+v, clients %v", out, e.clients)
	}

	e.cliErr, e.cliOut = nil, ""
	e.install("codex", Options{})
	e.have = nil
	if out := e.uninstall(); len(out) != 1 || out[0].Err != nil || len(out[0].Notes) != 1 {
		t.Fatalf("without the codex command = %+v", out)
	}
	if out := e.uninstall(); len(out) != 0 {
		t.Fatalf("nothing connected = %+v", out)
	}

	// Any other failure keeps the record, so it can be tried again.
	e.have = []string{"codex"}
	e.install("codex", Options{})
	e.cliErr, e.cliOut = errors.New("exit status 1"), "config.toml: permission denied"
	if out := e.uninstall(); len(out) != 1 || out[0].Err == nil {
		t.Fatalf("a real failure = %+v", out)
	}
	if recs, _ := e.Load(); len(recs) != 1 || len(e.clients) != 1 {
		t.Fatalf("records = %+v, clients = %v", recs, e.clients)
	}
}

func TestInstall_AgainRepairsAndKeepsWhatTheAgentMayDo(t *testing.T) {
	e := newEnv(t)
	first := e.install("cursor", Options{Groups: []string{"web", "mail"}, Scope: "all"})
	e.put("{}", ".cursor", "mcp.json") // the user cleaned the file up
	states, err := e.States(context.Background())
	if err != nil || len(states) != 3 { // claude, codex, cursor
		t.Fatalf("states = %+v, %v", states, err)
	}
	if st := states[2]; st.Agent != "cursor" || !st.Connected || st.Problem == "" {
		t.Fatalf("a removed entry is not noticed: %+v", st)
	}
	second := e.install("cursor", Options{})
	if second.ClientID == first.ClientID || !slices.Equal(second.Groups, []string{"web", "mail"}) || e.clients[second.ClientID].Scope != "all" || len(e.clients) != 1 {
		t.Fatalf("repaired = %+v, clients %v", second, e.clients)
	}
	if recs, _ := e.Load(); len(recs) != 1 {
		t.Fatalf("records = %+v", recs)
	}
	delete(e.clients, second.ClientID)
	if states, _ := e.States(context.Background()); states[2].Problem == "" {
		t.Fatal("a client that was deleted in Memo is not noticed")
	}
}

// Installs of earlier versions keep working: "agy", without the new fields.
func TestRecords_OfEarlierVersions(t *testing.T) {
	e := newEnv(t)
	file := e.put(`{"mcpServers":{"github":{"serverUrl":"https://example.com"},"memo":{"command":"memo"}}}`, ".gemini", "config", "mcp_config.json")
	recs, _ := json.Marshal([]map[string]any{{"agent": "agy", "client_id": "c9", "config_file": file, "at": "2026-12-03T10:00:00Z"}})
	if err := os.MkdirAll(filepath.Dir(e.Records), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.Records, recs, 0o600); err != nil {
		t.Fatal(err)
	}
	e.clients["c9"] = Client{ID: "c9"}
	if out := e.uninstall("agy"); len(out) != 1 || out[0].Err != nil || out[0].Agent != "antigravity" {
		t.Fatalf("uninstall = %+v", out)
	}
	if got := read(t, file); strings.Contains(got, "memo") || !strings.Contains(got, "github") {
		t.Fatalf("file = %s", got)
	}
}

func TestStates_GeminiCLIIsNotAntigravity(t *testing.T) {
	e := newEnv(t)
	e.have = nil
	e.put("{}", ".gemini", "settings.json")
	states, err := e.States(context.Background())
	if err != nil || len(states) != 1 || states[0].Agent != "gemini" || states[0].Connected {
		t.Fatalf("states = %+v, %v", states, err)
	}
}

func TestSkill_ForeignAndEditedOnesAreLeftAlone(t *testing.T) {
	e := newEnv(t)
	foreign := e.put("---\nname: someone-else\n---\n", ".claude", "skills", "memo", "SKILL.md")
	if res := e.install("claude-code", Options{Skill: true}); res.SkillFile != "" || res.Note == "" || !strings.Contains(read(t, foreign), "someone-else") {
		t.Fatalf("foreign skill: %+v", res)
	}

	res := e.install("codex", Options{Skill: true})
	setHash := func(text, hash string) {
		t.Helper()
		if err := os.WriteFile(res.SkillFile, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		recs, _ := e.Load()
		recs[recordOf(recs, "codex")].SkillHash = hash
		if err := saveRecords(e.Records, recs); err != nil {
			t.Fatal(err)
		}
		if err := RefreshSkills(e.Records); err != nil {
			t.Fatal(err)
		}
	}
	const old = "---\nname: memo\n---\nold text\n"
	v520 := read(t, filepath.Join("testdata", "skill-5.2.0.md"))
	for name, c := range map[string]struct{ text, hash string }{
		"an older text":             {old, textHash(old)},
		"5.2.0, which kept no hash": {v520, ""},
		"5.2.0 on Windows":          {strings.ReplaceAll(v520, "\n", "\r\n"), ""},
	} {
		if setHash(c.text, c.hash); read(t, res.SkillFile) != mcpserver.AgentSkill {
			t.Errorf("%s: not brought up to date", name)
		}
	}
	for name, c := range map[string]struct{ text, hash string }{
		"with a hash": {"---\nname: memo\n---\nmy own words\n", textHash(old)},
		"since 5.2.0": {v520 + "- Leave Memo alone in ~/work.\n", ""},
	} {
		if setHash(c.text, c.hash); read(t, res.SkillFile) != c.text {
			t.Errorf("%s: the user's edits were overwritten", name)
		}
	}
}

// On Windows Git checks texts out with \r\n line ends unless told not to. Memo would
// then write such a skill and not know it again.
func TestSkill_WrittenOnWindowsIsRemovedAgain(t *testing.T) {
	e := newEnv(t)
	res := e.install("claude-code", Options{Skill: true})
	fromWindows := func() {
		t.Helper()
		if err := os.WriteFile(res.SkillFile, []byte(strings.ReplaceAll(mcpserver.AgentSkill, "\n", "\r\n")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fromWindows()
	if again := e.install("claude-code", Options{Skill: true}); again.Note != "" {
		t.Errorf("Memo's own skill was taken for another one: %q", again.Note)
	}
	fromWindows()
	e.uninstall("claude-code")
	if _, err := os.Stat(res.SkillFile); !os.IsNotExist(err) {
		t.Errorf("the skill stayed behind after disconnecting (%v)", err)
	}
}

func TestSnippets_UseEachAgentsOwnFormat(t *testing.T) {
	e := newEnv(t)
	e.Command = "/opt/my apps/memo"
	all := map[string]Snippet{}
	for _, s := range e.Snippets("memo-mcp-abc") {
		all[s.Label] = s
		if !strings.Contains(s.Text, "memo-mcp-abc") || !strings.Contains(s.Text, e.DataDir) {
			t.Errorf("%s lacks the token or the data folder: %s", s.Label, s.Text)
		}
	}
	if len(all) != len(agents) {
		t.Fatalf("%d snippets for %d agents", len(all), len(agents))
	}
	if s := all["Claude Code"].Text; !strings.HasPrefix(s, "claude mcp add memo --scope user --env ") || !strings.HasSuffix(s, ` -- "/opt/my apps/memo" mcp`) {
		t.Errorf("Claude Code: %s", s)
	}
	if s := all["Codex"].Text; !strings.Contains(s, "[mcp_servers.memo]\ncommand = \"/opt/my apps/memo\"\nargs = [\"mcp\"]\nenv = { MEMO_DATA_DIR = ") {
		t.Errorf("Codex: %s", s)
	}
}

func TestTokens_FindsMemosAndNothingElse(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	e := newEnv(t)
	if _, _, known := e.Tokens("codex"); known {
		t.Fatal("no file, but known")
	}
	e.put("[mcp_servers.other]\nenv = { KEY = \"sk-secret\" }\n[mcp_servers.memo.env]\nMEMO_MCP_TOKEN = \"memo-mcp-0a1b\"\n", ".codex", "config.toml")
	tokens, file, known := e.Tokens("codex")
	if !known || !slices.Equal(tokens, []string{"memo-mcp-0a1b"}) || !strings.HasSuffix(file, "config.toml") {
		t.Fatalf("tokens = %v in %q, %v", tokens, file, known)
	}
}

// The agent starts the bridge from any folder; a relative data folder would
// then mean another one than the user's.
func TestServer_PinsAnAbsoluteDataDir(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	in := &Installer{DataDir: "data"}
	if got := in.server("tok").Env["MEMO_DATA_DIR"]; got != filepath.Join(wd, "data") {
		t.Fatalf("MEMO_DATA_DIR = %q", got)
	}
}

func TestParseObject_RefusesWhatIsNotPlainJSON(t *testing.T) {
	for _, bad := range []string{"[]", "null", `{"a":1} x`, "{/* c */}", `{"a":1,}`, `{"a":1,"a":2}`, `{"a":1`} {
		if _, err := parseObject([]byte(bad)); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	o, err := parseObject([]byte("  \n"))
	if err != nil || string(o.bytes()) != "{}" {
		t.Fatalf("empty file: %v", err)
	}
}
