// SPDX-License-Identifier: AGPL-3.0-or-later

// Package mcpinstall connects coding agents (Claude Code, Codex, Cursor…) to
// Memo's MCP server and disconnects them again. `memo mcp install` and the
// app's "Connect your agents" run the same code.
//
// Each agent gets its own client (token) and starts `memo mcp`, the stdio
// bridge, itself: that also starts Memo when it is not running. What was done
// is written down in mcp-installs.json, so that disconnecting undoes exactly
// that and nothing else.
package mcpinstall

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"memo/internal/fileutil"
	"memo/internal/mcpserver"
)

// Clients manages the MCP clients of the running backend.
type Clients interface {
	// CreateClient makes a client. nil groups and an empty scope mean the
	// defaults.
	CreateClient(ctx context.Context, name string, groups []string, scope string) (c Client, token string, err error)
	DeleteClient(ctx context.Context, id string) error
	// ClientByID reports false for a client that does not exist (any more).
	ClientByID(ctx context.Context, id string) (Client, bool, error)
}

// Client is an MCP client as far as connecting an agent is concerned.
type Client struct {
	ID     string
	Groups []string
	Scope  string
}

// Record is one connected agent in mcp-installs.json.
type Record struct {
	Agent      string    `json:"agent"`
	ClientID   string    `json:"client_id"`
	ConfigFile string    `json:"config_file,omitempty"` // the file Memo edited
	SkillFile  string    `json:"skill_file,omitempty"`  // the SKILL.md Memo wrote
	SkillHash  string    `json:"skill_hash,omitempty"`  // of the text Memo wrote there
	At         time.Time `json:"at"`

	Backup      string   `json:"backup,omitempty"`       // copy of ConfigFile from before
	CreatedFile bool     `json:"created_file,omitempty"` // there was no ConfigFile before
	Parents     []string `json:"parents,omitempty"`      // where in it the entry is
	HadParents  int      `json:"had_parents,omitempty"`  // how many of Parents were there before
	// Manual: Memo could not write the file and showed the user what to add.
	Manual bool `json:"manual,omitempty"`
}

// Installer connects agents on this computer. The function fields are
// replaced in tests, which must never touch the user's real configuration.
type Installer struct {
	Home       string
	ConfigHome string // os.UserConfigDir
	GOOS       string
	LookPath   func(string) (string, error)
	Dirs       []string // searched when LookPath finds nothing
	Run        func(name string, args ...string) ([]byte, error)
	Clients    Clients

	Records string // path of mcp-installs.json
	Command string // the memo program
	Port    int
	DataDir string
}

// New returns an Installer for the current user. records is the path of
// mcp-installs.json, dataDir Memo's data folder.
func New(c Clients, records, dataDir string, port int) (*Installer, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	configHome, err := os.UserConfigDir()
	if err != nil {
		configHome = filepath.Join(home, ".config")
	}
	return &Installer{
		Home: home, ConfigHome: configHome, GOOS: runtime.GOOS,
		LookPath: exec.LookPath, Dirs: commandDirs(home, runtime.GOOS), Run: runCommand, Clients: c,
		Records: records, Command: memoCommand(home), Port: port, DataDir: dataDir,
	}, nil
}

func runCommand(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if filepath.IsAbs(name) {
		// An npm-installed command needs the node next to it.
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(name)+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return cmd.CombinedOutput()
}

// memoCommand is the program the agent will start: this one. An AppImage runs
// from a folder that is gone when it exits; it keeps a copy of the command in
// ~/.memo/bin (run_memo.sh).
func memoCommand(home string) string {
	exe, err := os.Executable()
	if err != nil {
		return "memo"
	}
	if os.Getenv("APPIMAGE") != "" || strings.Contains(exe, "/.mount_") {
		if kept := filepath.Join(home, ".memo", "bin", "memo"); exists(kept) {
			return kept
		}
	}
	return exe
}

// server is how the agent starts Memo. Besides the token it pins the data
// folder as an absolute path: the agent starts the bridge from whatever
// folder it happens to be in, and an unset MEMO_DATA_DIR means "./data"
// relative to that, so every project would get an empty Memo of its own.
func (in *Installer) server(token string) server {
	s := server{Command: in.Command, Args: []string{"mcp"}, Env: map[string]string{"MEMO_MCP_TOKEN": token}}
	if in.Port != 0 && in.Port != 8090 {
		s.Args = append(s.Args, "--port", fmt.Sprint(in.Port))
	}
	if dir, err := filepath.Abs(in.DataDir); err == nil {
		s.Env["MEMO_DATA_DIR"] = dir
	}
	return s
}

// Load returns the connected agents.
func (in *Installer) Load() ([]Record, error) { return loadRecords(in.Records) }

func loadRecords(path string) ([]Record, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var recs []Record
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i := range recs {
		if a, ok := Find(recs[i].Agent); ok {
			recs[i].Agent = a.Name // "agy" of earlier versions
			if len(recs[i].Parents) == 0 && recs[i].ConfigFile != "" {
				recs[i].Parents, recs[i].HadParents = []string{"mcpServers"}, 1
			}
		}
	}
	return recs, nil
}

func saveRecords(path string, recs []Record) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if recs == nil {
		recs = []Record{}
	}
	data, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return err
	}
	return fileutil.AtomicWrite(path, data, 0o600)
}

func recordOf(recs []Record, agent string) int {
	return slices.IndexFunc(recs, func(r Record) bool { return r.Agent == agent })
}

// Options of one install.
type Options struct {
	// Groups and Scope are what the agent may do. nil and "" keep what a
	// connected agent has, and mean the defaults for a new one.
	Groups []string
	Scope  string
	Skill  bool // also write the "using Memo" skill
}

// Result says what Install did.
type Result struct {
	Agent      string   `json:"agent"`
	Label      string   `json:"label"`
	ClientID   string   `json:"client_id"`
	Groups     []string `json:"groups"`
	ConfigFile string   `json:"config_file,omitempty"`
	SkillFile  string   `json:"skill_file,omitempty"`
	Note       string   `json:"note,omitempty"` // something the user should know
	// Manual is set when the user has to add the entry: Snippet to File.
	Manual *Manual `json:"manual,omitempty"`
}

// Manual is what a person adds by hand when Memo cannot write the file.
type Manual struct {
	File    string `json:"file"`
	Snippet string `json:"snippet"`
	Reason  string `json:"reason"`
}

// Install connects an agent. An agent that is connected already is connected
// afresh: that repairs a configuration somebody removed or changed by hand.
func (in *Installer) Install(ctx context.Context, name string, o Options) (Result, error) {
	a, ok := Find(name)
	if !ok {
		return Result{}, fmt.Errorf("unknown agent %q (%s)", name, strings.Join(Names(), ", "))
	}
	if a.addArgs != nil {
		if _, ok := in.find(a.command); !ok {
			return Result{}, fmt.Errorf("the %s command was not found; install %s first", a.command, a.Label)
		}
	}
	recs, err := in.Load()
	if err != nil {
		return Result{}, err
	}
	oldClient := ""
	var before Record
	if i := recordOf(recs, a.Name); i >= 0 {
		old := recs[i]
		if c, ok, err := in.Clients.ClientByID(ctx, old.ClientID); err != nil {
			return Result{}, err
		} else if ok {
			oldClient = old.ClientID
			if o.Groups == nil {
				o.Groups = c.Groups
			}
			if o.Scope == "" {
				o.Scope = c.Scope
			}
		}
		if _, err := in.unregister(a, old); err != nil {
			return Result{}, err
		}
		before = old
		recs = slices.Delete(recs, i, i+1)
	}

	client, token, err := in.Clients.CreateClient(ctx, a.Name, o.Groups, o.Scope)
	if err != nil {
		return Result{}, err
	}
	// A skill from before stays Memo's to remove, also when it is not asked
	// for again.
	rec := Record{Agent: a.Name, ClientID: client.ID, SkillFile: before.SkillFile, SkillHash: before.SkillHash, At: time.Now().UTC()}
	manual, err := in.register(a, in.server(token), &rec)
	if err != nil {
		// Do not leave a client behind whose token was never handed over.
		_ = in.Clients.DeleteClient(ctx, client.ID)
		return Result{}, err
	}
	res := Result{Agent: a.Name, Label: a.Label, ClientID: client.ID, Groups: client.Groups, ConfigFile: rec.ConfigFile, Manual: manual}
	if o.Skill && a.skillDir != nil {
		if err := writeSkill(a.skillDir(in.Home), &rec); err != nil {
			res.Note = err.Error()
		}
	}
	res.SkillFile = rec.SkillFile
	if err := saveRecords(in.Records, append(recs, rec)); err != nil {
		return Result{}, err
	}
	if oldClient != "" {
		_ = in.Clients.DeleteClient(ctx, oldClient)
	}
	return res, nil
}

// register adds Memo to the agent's configuration and notes in rec what it
// did. manual is set when only the user can do it.
func (in *Installer) register(a Agent, s server, rec *Record) (manual *Manual, err error) {
	if a.addArgs != nil {
		return nil, in.runAgent(a, a.addArgs(s))
	}
	cfg, known := a.config(in)
	byHand := func(reason string) *Manual {
		rec.Manual = true
		return &Manual{File: cfg.path, Snippet: snippet(cfg, s), Reason: reason}
	}
	if !known {
		return byHand("the vendor's documentation does not describe this version's file, so Memo does not write to it"), nil
	}
	path := cfg.path
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real // write into a linked file, do not replace the link
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	missing := err != nil
	if _, err := parseObject(data); err != nil {
		return byHand("the file has comments or is not plain JSON, so Memo does not write to it"), nil
	}
	out, had, err := addEntry(data, cfg.parents, cfg.entry(s))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	backup := ""
	if !missing {
		backup = path + ".memo-backup"
		if err := fileutil.AtomicWrite(backup, data, 0o600); err != nil {
			return nil, err
		}
	}
	if err := fileutil.AtomicWrite(path, indented(out, data), 0o600); err != nil {
		return nil, err
	}
	rec.ConfigFile, rec.Backup, rec.CreatedFile, rec.Parents, rec.HadParents = path, backup, missing, cfg.parents, had
	return nil, nil
}

func (in *Installer) runAgent(a Agent, args []string) error {
	command, ok := in.find(a.command)
	if !ok {
		return fmt.Errorf("the %s command was not found", a.command)
	}
	out, err := in.Run(command, args...)
	if err == nil {
		return nil
	}
	return &agentError{command: a.command + " " + strings.Join(args[:2], " "), output: strings.TrimSpace(string(out)), err: err}
}

// agentError is a failed call of an agent's own command. The arguments are
// left out of the text: they contain the token.
type agentError struct {
	command, output string
	err             error
}

func (e *agentError) Error() string { return fmt.Sprintf("%s: %v: %s", e.command, e.err, e.output) }
func (e *agentError) Unwrap() error { return e.err }

var nothingThereRe = regexp.MustCompile(`(?i)\bno\b.*\bserver\b|not found|does not exist`)

// unregister takes Memo out of the agent's configuration. An entry that is
// gone already is what the caller wants, not an error; note says so.
func (in *Installer) unregister(a Agent, rec Record) (note string, err error) {
	if rec.Manual {
		return "remove the \"memo\" entry from its configuration yourself; Memo did not write it", nil
	}
	if a.addArgs != nil {
		if _, ok := in.find(a.command); !ok {
			return "the " + a.command + " command is gone, so there was nothing to remove there", nil
		}
		err := in.runAgent(a, a.removeArgs)
		var ae *agentError
		if errors.As(err, &ae) && nothingThereRe.MatchString(ae.output) {
			return "Memo was not in its configuration any more", nil
		}
		return "", err
	}
	data, err := os.ReadFile(rec.ConfigFile)
	if errors.Is(err, os.ErrNotExist) {
		return "its configuration file is gone", nil
	}
	if err != nil {
		return "", err
	}
	out, removed, err := removeEntry(data, rec.Parents, rec.HadParents)
	if err != nil {
		if !strings.Contains(string(data), "MEMO_MCP_TOKEN") {
			return "Memo was not in its configuration any more", nil
		}
		return "", fmt.Errorf("%s is not plain JSON any more; remove the \"memo\" entry by hand, then try again", rec.ConfigFile)
	}
	switch {
	case !removed:
		note = "Memo was not in its configuration any more"
	case rec.CreatedFile && string(out) == "{}":
		err = os.Remove(rec.ConfigFile)
	default:
		err = fileutil.AtomicWrite(rec.ConfigFile, indented(out, data), 0o600)
	}
	if err == nil && rec.Backup != "" {
		_ = os.Remove(rec.Backup) // it may hold other servers' keys
	}
	return note, err
}

// Removed says what became of one agent in Uninstall.
type Removed struct {
	Agent string
	Label string
	Notes []string
	Err   error // it is still connected
}

// Uninstall disconnects the named agents, all of them when names is empty.
// Agents that were not connected are not in the result.
func (in *Installer) Uninstall(ctx context.Context, names []string) ([]Removed, error) {
	want := map[string]bool{}
	for _, n := range names {
		a, ok := Find(n)
		if !ok {
			return nil, fmt.Errorf("unknown agent %q (%s)", n, strings.Join(Names(), ", "))
		}
		want[a.Name] = true
	}
	recs, err := in.Load()
	if err != nil {
		return nil, err
	}
	var keep []Record
	var out []Removed
	for _, rec := range recs {
		a, ok := Find(rec.Agent)
		if !ok || len(want) > 0 && !want[rec.Agent] {
			keep = append(keep, rec)
			continue
		}
		r := Removed{Agent: a.Name, Label: a.Label}
		note, err := in.unregister(a, rec)
		if err != nil {
			r.Err = err
			keep = append(keep, rec)
			out = append(out, r)
			continue
		}
		if note != "" {
			r.Notes = append(r.Notes, note)
		}
		removeSkill(rec)
		if err := in.Clients.DeleteClient(ctx, rec.ClientID); err != nil {
			r.Notes = append(r.Notes, fmt.Sprintf("client %s: %v", rec.ClientID, err))
		}
		out = append(out, r)
	}
	return out, saveRecords(in.Records, keep)
}

// State is one agent as the app and the doctor show it.
type State struct {
	Agent      string `json:"agent"`
	Label      string `json:"label"`
	Found      bool   `json:"found"` // in use on this computer
	Connected  bool   `json:"connected"`
	Manual     bool   `json:"manual,omitempty"` // the user added the entry
	ClientID   string `json:"client_id,omitempty"`
	ConfigFile string `json:"config_file,omitempty"`
	// Problem says why a connected agent will not reach Memo, "" when
	// nothing is wrong: connecting it again repairs that.
	Problem string `json:"problem,omitempty"`
}

// States lists every agent that is in use here or connected.
func (in *Installer) States(ctx context.Context) ([]State, error) {
	recs, err := in.Load()
	if err != nil {
		return nil, err
	}
	out := []State{}
	for _, a := range agents {
		st := State{Agent: a.Name, Label: a.Label, Found: in.found(a)}
		if i := recordOf(recs, a.Name); i >= 0 {
			rec := recs[i]
			st.Connected, st.Manual, st.ClientID, st.ConfigFile = true, rec.Manual, rec.ClientID, rec.ConfigFile
			if _, ok, err := in.Clients.ClientByID(ctx, rec.ClientID); err == nil && !ok {
				st.Problem = "its permission was deleted in Memo"
			} else if entryGone(rec) {
				st.Problem = "Memo is no longer in " + rec.ConfigFile
			}
		}
		if st.Found || st.Connected {
			out = append(out, st)
		}
	}
	return out, nil
}

// entryGone reports whether somebody took Memo out of the file it was
// written to.
func entryGone(rec Record) bool {
	if rec.ConfigFile == "" {
		return false
	}
	data, err := os.ReadFile(rec.ConfigFile)
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	return !strings.Contains(string(data), "MEMO_MCP_TOKEN")
}

var tokenRe = regexp.MustCompile(`memo-mcp-[0-9A-Za-z_-]+`)

// Tokens returns Memo's tokens in the agent's configuration, for checking
// them. known is false when Memo cannot tell where that configuration is.
// Nothing else is read out of the file.
func (in *Installer) Tokens(agent string) (tokens []string, file string, known bool) {
	switch agent {
	case "claude-code":
		file = filepath.Join(firstOf(os.Getenv("CLAUDE_CONFIG_DIR"), in.Home), ".claude.json")
	case "codex":
		file = filepath.Join(firstOf(os.Getenv("CODEX_HOME"), filepath.Join(in.Home, ".codex")), "config.toml")
	default:
		a, ok := Find(agent)
		if !ok || a.config == nil {
			return nil, "", false
		}
		cfg, _ := a.config(in)
		file = cfg.path
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, file, false
	}
	return tokenRe.FindAllString(string(data), -1), file, true
}

// ── the "using Memo" skill ───────────────────────────────────────────────

// skillMarker is how Memo recognises a SKILL.md it wrote.
const skillMarker = "\nname: memo\n"

// skillHash520 is the text 5.2.0 installed, which kept no hash of it.
const skillHash520 = "fd2a307a93696444"

// readSkill returns an installed skill with plain line ends: the Windows build
// of 5.2.0 wrote them as \r\n.
func readSkill(path string) (string, error) {
	data, err := os.ReadFile(path)
	return strings.ReplaceAll(string(data), "\r\n", "\n"), err
}

// writeSkill writes the embedded skill into dir/memo/SKILL.md, refusing to
// overwrite a different skill that happens to be called memo.
func writeSkill(dir string, rec *Record) error {
	path := filepath.Join(dir, "memo", "SKILL.md")
	if old, err := readSkill(path); err == nil && !strings.Contains(old, skillMarker) {
		return fmt.Errorf("%s exists and is not Memo's skill; left as it is", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := fileutil.AtomicWrite(path, []byte(mcpserver.AgentSkill), 0o644); err != nil {
		return err
	}
	rec.SkillFile, rec.SkillHash = path, textHash(mcpserver.AgentSkill)
	return nil
}

func removeSkill(rec Record) {
	if rec.SkillFile == "" {
		return
	}
	if old, err := readSkill(rec.SkillFile); err == nil && strings.Contains(old, skillMarker) {
		_ = os.Remove(rec.SkillFile)
		_ = os.Remove(filepath.Dir(rec.SkillFile)) // only if empty
	}
}

// RefreshSkills brings the installed skills up to this version's text, so an
// update of Memo does not leave agents with instructions for old tools. A
// skill the user has edited is left alone.
func RefreshSkills(records string) error {
	recs, err := loadRecords(records)
	if err != nil {
		return err
	}
	now, changed := textHash(mcpserver.AgentSkill), false
	for i := range recs {
		rec := &recs[i]
		if rec.SkillFile == "" || rec.SkillHash == now {
			continue
		}
		old, err := readSkill(rec.SkillFile)
		if err != nil || !strings.Contains(old, skillMarker) {
			continue
		}
		if textHash(old) != cmp.Or(rec.SkillHash, skillHash520) {
			continue
		}
		if err := fileutil.AtomicWrite(rec.SkillFile, []byte(mcpserver.AgentSkill), 0o644); err != nil {
			return err
		}
		rec.SkillHash, changed = now, true
	}
	if !changed {
		return nil
	}
	return saveRecords(records, recs)
}

func textHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// ── setup by hand ────────────────────────────────────────────────────────

// Snippet is the setup of one agent for copying.
type Snippet struct {
	Label string `json:"label"`
	File  string `json:"file,omitempty"` // where it goes; empty for a command
	Text  string `json:"text"`
}

// Snippets are ready to paste for a client that was created by hand.
func (in *Installer) Snippets(token string) []Snippet {
	s := in.server(token)
	out := []Snippet{}
	for _, a := range agents {
		switch {
		case a.Name == "codex":
			out = append(out, Snippet{Label: a.Label, File: filepath.Join(in.Home, ".codex", "config.toml"), Text: codexTOML(s)})
		case a.addArgs != nil:
			words := []string{a.command, "mcp", "add", "memo", "--scope", "user"}
			for _, k := range sortedKeys(s.Env) {
				words = append(words, "--env", k+"="+s.Env[k])
			}
			words = append(append(words, "--", s.Command), s.Args...)
			out = append(out, Snippet{Label: a.Label, Text: commandLine(words)})
		default:
			cfg, _ := a.config(in)
			out = append(out, Snippet{Label: a.Label, File: cfg.path, Text: snippet(cfg, s)})
		}
	}
	return out
}

// snippet is the entry with the keys around it.
func snippet(cfg configFile, s server) string {
	out, _, err := addEntry(nil, cfg.parents, cfg.entry(s))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(indented(out, nil)))
}

func codexTOML(s server) string {
	var env []string
	for _, k := range sortedKeys(s.Env) {
		env = append(env, fmt.Sprintf("%s = %q", k, s.Env[k]))
	}
	return fmt.Sprintf("[mcp_servers.memo]\ncommand = %q\nargs = %s\nenv = { %s }\nstartup_timeout_sec = 60\ntool_timeout_sec = 120",
		s.Command, plainJSON(s.Args), strings.Join(env, ", "))
}

func commandLine(words []string) string {
	out := make([]string, len(words))
	for i, w := range words {
		if strings.ContainsAny(w, " \t()&") {
			w = `"` + w + `"`
		}
		out[i] = w
	}
	return strings.Join(out, " ")
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func sortedKeys(m map[string]string) []string { return slices.Sorted(maps.Keys(m)) }
