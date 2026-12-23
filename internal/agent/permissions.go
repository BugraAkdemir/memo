package agent

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"memo/internal/agent/tools"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/project"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// PermissionPolicy defines how the system handles tool requests.
type PermissionPolicy string

const (
	PromptAlways PermissionPolicy = "prompt"
	AllowOnce    PermissionPolicy = "allow_once"
	AllowSession PermissionPolicy = "allow_session"
	AllowForever PermissionPolicy = "allow_forever"
	DenyOnce     PermissionPolicy = "deny_once"
	DenyForever  PermissionPolicy = "deny_forever"
)

// ValidPolicy reports whether p is an answer a client may give. An unknown word
// must never count as a yes.
func ValidPolicy(p PermissionPolicy) bool {
	switch p {
	case AllowOnce, AllowSession, AllowForever, DenyOnce, DenyForever:
		return true
	}
	return false
}

// PermissionRecord represents a stored permission rule.
type PermissionRecord struct {
	ID        string           `json:"id"`
	ToolName  string           `json:"tool_name"`
	ArgsHash  string           `json:"args_hash"`
	Policy    PermissionPolicy `json:"policy"`
	CreatedAt time.Time        `json:"created_at"`
	UpdatedAt time.Time        `json:"updated_at"`
	// Command and Cwd limit a run_command rule to that command (see
	// commandCovered). Project limits the rule to one project folder. All three
	// are empty in rules saved by older versions, which stay as wide as they were.
	Command string `json:"command,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Project string `json:"project,omitempty"`
}

// covers reports whether the rule is about this call. exact is true when it was
// given for this very command.
func (r PermissionRecord) covers(toolName string, cmd tools.RunCommandArgs, root string) (ok, exact bool) {
	if r.ToolName != toolName || (r.Project != "" && r.Project != root) {
		return false, false
	}
	if r.Command == "" {
		return true, false
	}
	return commandCovered(r, cmd)
}

// commandCovered: the same command in the same folder, or, when the rule is a
// safe prefix by the rules for project permissions ("go test ./internal", never
// a shell, an interpreter or a chain of commands), a command that only adds to
// it ("go test ./internal -run X").
func commandCovered(r PermissionRecord, cmd tools.RunCommandArgs) (ok, exact bool) {
	if strings.TrimSpace(cmd.Command) == r.Command && strings.TrimSpace(cmd.CWD) == r.Cwd {
		return true, true
	}
	rule := &project.Permissions{AllowedCommands: []string{r.Command}}
	return rule.ValidateRules() == nil && rule.MatchesCommand(cmd.Command), false
}

func commandArgs(toolName string, args json.RawMessage) tools.RunCommandArgs {
	var cmd tools.RunCommandArgs
	if toolName == "run_command" {
		_ = json.Unmarshal(args, &cmd)
	}
	return cmd
}

func firstRoot(projectRoot []string) string {
	if len(projectRoot) == 0 || projectRoot[0] == "" {
		return ""
	}
	return filepath.Clean(projectRoot[0])
}

// RememberScope says what "always allow" would cover for this call: "command"
// (this command in this project), "tool" (this tool in this project), or "" when
// it is not offered. Only the tools a project file may pre-approve qualify: they
// change files inside the project and can be undone. Everything that sends,
// spends, deletes a file or leaves the project asks every time.
func RememberScope(toolName string, risk tools.CommandRisk) string {
	if toolName == "run_command" {
		if risk.Kind == tools.RiskOutside || risk.Kind == tools.RiskOpaque {
			return ""
		}
		return "command"
	}
	if project.PreapprovableTools[toolName] {
		return "tool"
	}
	return ""
}

// PermissionResult indicates whether a tool is allowed to execute.
type PermissionResult struct {
	Allowed     bool
	NeedPrompt  bool
	ToolName    string
	Args        json.RawMessage
	DangerLevel DangerLevel
	// Exact: the yes was given for this very command, not for the tool as a whole.
	Exact bool
}

// ProjectPermissionChecker checks whether a project authorizes a tool execution.
type ProjectPermissionChecker interface {
	CheckProjectPermission(path, toolName string, args json.RawMessage) (allowed bool, matched bool)
}

// PermissionManager handles tool execution authorizations.
type PermissionManager struct {
	mu                   sync.RWMutex
	filePath             string
	sessionPermissions   map[string]PermissionPolicy
	permanentPermissions []PermissionRecord
	projectChecker       ProjectPermissionChecker
}

func NewPermissionManager(dataDir string) *PermissionManager {
	pm := &PermissionManager{
		filePath:           filepath.Join(dataDir, "permissions.json"),
		sessionPermissions: make(map[string]PermissionPolicy),
	}
	pm.Load()
	return pm
}

// SetProjectChecker sets the per-project permission checker.
func (pm *PermissionManager) SetProjectChecker(pc ProjectPermissionChecker) {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.projectChecker = pc
}

// Check evaluates if a tool call is allowed. If projectRoot is provided,
// project-level permissions (e.g. .memo/permissions.json) are checked first.
func (pm *PermissionManager) Check(toolName string, args json.RawMessage, dangerLevel DangerLevel, projectRoot ...string) PermissionResult {
	// Safe tools are always allowed silently
	if dangerLevel == Safe {
		return PermissionResult{
			Allowed:     true,
			NeedPrompt:  false,
			ToolName:    toolName,
			Args:        args,
			DangerLevel: dangerLevel,
		}
	}

	root := firstRoot(projectRoot)
	cmd := commandArgs(toolName, args)

	pm.mu.RLock()
	checker := pm.projectChecker
	// A stored "never" beats every kind of yes.
	for _, perm := range pm.permanentPermissions {
		if perm.Policy != DenyForever {
			continue
		}
		if ok, _ := perm.covers(toolName, cmd, root); ok {
			pm.mu.RUnlock()
			return PermissionResult{Allowed: false, NeedPrompt: false}
		}
	}
	pm.mu.RUnlock()

	// Check project-level permissions first if in a project context
	if len(projectRoot) > 0 && projectRoot[0] != "" && checker != nil {
		if allowed, matched := checker.CheckProjectPermission(projectRoot[0], toolName, args); matched {
			if allowed {
				return PermissionResult{
					Allowed:     true,
					NeedPrompt:  false,
					ToolName:    toolName,
					Args:        args,
					DangerLevel: dangerLevel,
				}
			}
		}
	}

	argsHash := hashArgs(args)
	specificKey := toolName + ":" + argsHash
	// AllowSession is keyed by tool name and project (wildcardKey) — so "allow in
	// session" applies to all invocations of the tool there, not just the exact
	// same args.
	wildcardKey := toolName + ":*" + root

	pm.mu.RLock()
	defer pm.mu.RUnlock()

	// 1. Check session permissions (specific first, then wildcard fallback)
	for _, key := range []string{specificKey, wildcardKey} {
		if policy, ok := pm.sessionPermissions[key]; ok {
			if policy == AllowSession || policy == AllowOnce {
				return PermissionResult{Allowed: true, NeedPrompt: false}
			}
			if policy == DenyOnce {
				return PermissionResult{Allowed: false, NeedPrompt: false}
			}
		}
	}

	// 2. Check permanent permissions (denials were handled above)
	for _, perm := range pm.permanentPermissions {
		if perm.Policy != AllowForever {
			continue
		}
		if ok, exact := perm.covers(toolName, cmd, root); ok {
			return PermissionResult{Allowed: true, NeedPrompt: false, Exact: exact}
		}
	}

	// 3. Fallback to prompt
	return PermissionResult{
		Allowed:     false,
		NeedPrompt:  true,
		ToolName:    toolName,
		Args:        args,
		DangerLevel: dangerLevel,
	}
}

// HandleResponse processes the user's response to a permission prompt. With
// projectRoot, a lasting answer counts for that project only; a lasting answer
// about run_command always counts for that command only.
func (pm *PermissionManager) HandleResponse(toolName string, args json.RawMessage, policy PermissionPolicy, projectRoot ...string) {
	argsHash := hashArgs(args)
	specificKey := toolName + ":" + argsHash
	root := firstRoot(projectRoot)
	// AllowSession stored under wildcard so all future calls to this tool are covered.
	wildcardKey := toolName + ":*" + root
	cmd := commandArgs(toolName, args)
	command, cwd := strings.TrimSpace(cmd.Command), strings.TrimSpace(cmd.CWD)

	pm.mu.Lock()
	defer pm.mu.Unlock()

	now := time.Now()

	switch policy {
	case AllowOnce, DenyOnce:
		// Specific to this exact invocation; ClearOnce removes it afterward.
		pm.sessionPermissions[specificKey] = policy
	case AllowSession:
		// Wildcard: allow all future calls to this tool in this session.
		pm.sessionPermissions[wildcardKey] = policy
	case AllowForever, DenyForever:
		if toolName == "run_command" && command == "" {
			return // nothing a lasting rule could be about
		}
		found := false
		for i, perm := range pm.permanentPermissions {
			if perm.ToolName == toolName && perm.Command == command && perm.Cwd == cwd && perm.Project == root {
				pm.permanentPermissions[i].Policy = policy
				pm.permanentPermissions[i].UpdatedAt = now
				found = true
				break
			}
		}
		if !found {
			pm.permanentPermissions = append(pm.permanentPermissions, PermissionRecord{
				ID:        generateID(),
				ToolName:  toolName,
				ArgsHash:  argsHash,
				Policy:    policy,
				CreatedAt: now,
				UpdatedAt: now,
				Command:   command,
				Cwd:       cwd,
				Project:   root,
			})
		}
		pm.saveLocked()
	}
}

// ClearOnce removes AllowOnce and DenyOnce entries for this exact invocation.
// Must be called after a tool executes OR after permission is denied, so that
// the next attempt with the same args prompts the user again.
func (pm *PermissionManager) ClearOnce(toolName string, args json.RawMessage) {
	argsHash := hashArgs(args)
	key := toolName + ":" + argsHash

	pm.mu.Lock()
	defer pm.mu.Unlock()

	if policy, ok := pm.sessionPermissions[key]; ok {
		if policy == AllowOnce || policy == DenyOnce {
			delete(pm.sessionPermissions, key)
		}
	}
}

func (pm *PermissionManager) ListPermanent() []PermissionRecord {
	pm.mu.RLock()
	defer pm.mu.RUnlock()
	res := make([]PermissionRecord, len(pm.permanentPermissions))
	copy(res, pm.permanentPermissions)
	return res
}

func (pm *PermissionManager) Revoke(id string) error {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	for i, perm := range pm.permanentPermissions {
		if perm.ID == id {
			pm.permanentPermissions = append(pm.permanentPermissions[:i], pm.permanentPermissions[i+1:]...)
			pm.saveLocked()
			return nil
		}
	}
	return fmt.Errorf("permission not found")
}

func (pm *PermissionManager) ClearAll() {
	pm.mu.Lock()
	defer pm.mu.Unlock()
	pm.permanentPermissions = []PermissionRecord{}
	pm.saveLocked()
}

func (pm *PermissionManager) Load() {
	pm.mu.Lock()
	defer pm.mu.Unlock()

	data, err := os.ReadFile(pm.filePath)
	if err != nil {
		if !os.IsNotExist(err) {
			logx.Printf("AGENT: failed to load permissions: %v", err)
		}
		return
	}

	if err := json.Unmarshal(data, &pm.permanentPermissions); err != nil {
		logx.Printf("AGENT: failed to parse permissions: %v", err)
	}
}

func (pm *PermissionManager) saveLocked() {
	data, err := json.MarshalIndent(pm.permanentPermissions, "", "  ")
	if err != nil {
		logx.Printf("AGENT: failed to marshal permissions: %v", err)
		return
	}

	if fileutil.Held(pm.filePath) {
		return
	}
	dir := filepath.Dir(pm.filePath)
	if err := os.MkdirAll(dir, 0755); err != nil {
		logx.Printf("AGENT: failed to create permissions dir: %v", err)
		return
	}

	if err := os.WriteFile(pm.filePath, data, 0600); err != nil {
		logx.Printf("AGENT: failed to write permissions: %v", err)
	}
}

// hashArgs normalizes JSON before hashing so that different key orderings
// from different LLM outputs produce the same hash for equivalent args.
func hashArgs(args json.RawMessage) string {
	var v interface{}
	if err := json.Unmarshal(args, &v); err == nil {
		if canonical, err := json.Marshal(v); err == nil {
			hash := sha256.Sum256(canonical)
			return hex.EncodeToString(hash[:])
		}
	}
	hash := sha256.Sum256(args)
	return hex.EncodeToString(hash[:])
}

func generateID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err == nil {
		return hex.EncodeToString(b)
	}
	return fmt.Sprintf("%d", time.Now().UnixNano())
}
