// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"memo/internal/agentcli"
	"memo/internal/browseropen"
	"memo/internal/bysystem"
	"memo/internal/cliproxy"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/models"
	"memo/internal/provider"
)

// A Claude subscription in a Memo that is part of the system. Anthropic lets a
// subscription be used in its own programs and not through the sign-in of another
// one (https://code.claude.com/docs/en/legal-and-compliance), so here Claude Code
// itself is signed in to, with its own command, and answers in the chat as the
// program it is. Memo never sees the credentials.

// claudeCodeName is the provider Memo adds once Claude Code is signed in to.
const claudeCodeName = "Claude Code"

type claudeCodeAccount struct {
	mu       sync.Mutex
	known    claudeSignIn // the last answer of `claude auth status`
	askedAt  time.Time
	login    models.SubscriptionLogin
	stop     context.CancelFunc
	attempts int
}

type claudeSignIn struct {
	SignedIn bool   `json:"loggedIn"`
	Email    string `json:"email"`
}

const (
	claudeStatusFor  = 10 * time.Second
	claudeLoginLimit = 6 * time.Minute
)

var (
	claudePageWait = 25 * time.Second
	openClaudePage = browseropen.OpenURL
	claudeCodeOnly = bysystem.Installed // a variable for the tests
)

// account asks Claude Code who is signed in. The answer is kept for a moment: the
// settings page asks every few seconds, and each time a program has to start.
func (c *claudeCodeAccount) account(ctx context.Context) claudeSignIn {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.askedAt) < claudeStatusFor {
		return c.known
	}
	c.known, c.askedAt = claudeSignIn{}, time.Now()
	claude, ok := agentcli.Find("claude")
	if !ok {
		return c.known
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// It ends with 1 when nobody is signed in, and still says so on its output.
	out, _ := exec.CommandContext(ctx, claude, "auth", "status").Output()
	var now claudeSignIn
	if err := json.Unmarshal(out, &now); err == nil {
		c.known = now
	}
	return c.known
}

func (c *claudeCodeAccount) forget() {
	c.mu.Lock()
	c.askedAt = time.Time{}
	c.mu.Unlock()
}

func (c *claudeCodeAccount) loginState() models.SubscriptionLogin {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.login
}

func (c *claudeCodeAccount) cancel() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stop != nil {
		c.stop()
		c.stop = nil
	}
	c.attempts++
	c.login = models.SubscriptionLogin{}
}

// signInPageShim stands in for xdg-open while Claude Code signs in: it only tells
// Memo the address. Memo opens the page, and has it to show for copying too.
const signInPageShim = "#!/bin/sh\nprintf '%s\\n' \"$1\" >&3\n"

// startLogin runs `claude auth login` and returns the address of the sign-in page.
// done is called when the program has ended well.
func (c *claudeCodeAccount) startLogin(ctx context.Context, claude string, done func()) (string, error) {
	dir := config.DataPath("claude-code")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	if err := fileutil.AtomicWrite(filepath.Join(dir, "xdg-open"), []byte(signInPageShim), 0o700); err != nil {
		return "", err
	}
	c.cancel()
	pageR, pageW, err := os.Pipe()
	if err != nil {
		return "", err
	}
	lctx, stop := context.WithTimeout(ctx, claudeLoginLimit)
	cmd := exec.CommandContext(lctx, claude, "auth", "login", "--claudeai")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "BROWSER="+filepath.Join(dir, "xdg-open"))
	cmd.ExtraFiles = []*os.File{pageW}
	cmd.WaitDelay = 5 * time.Second
	var said strings.Builder
	cmd.Stderr = &said
	// It reads a code there that a person may type; an end of input would be an answer.
	stdin, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	_ = pageW.Close()
	if err != nil {
		stop()
		_ = pageR.Close()
		return "", fmt.Errorf("claude auth login: %w", err)
	}
	c.mu.Lock()
	c.stop, c.login = stop, models.SubscriptionLogin{Provider: cliproxy.ProviderClaude, Running: true}
	attempt := c.attempts
	c.mu.Unlock()

	page := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(io.LimitReader(pageR, 16<<10)).ReadString('\n')
		_ = pageR.Close()
		page <- strings.TrimSpace(line)
	}()
	ended := make(chan struct{})
	go func() {
		err := cmd.Wait()
		_ = stdin.Close()
		stop()
		c.mu.Lock()
		current := c.attempts == attempt
		if current {
			c.login.Running, c.login.Done = false, true
			if err != nil {
				c.login.Error = firstNonBlank(strings.TrimSpace(said.String()), err.Error())
			}
			c.askedAt = time.Time{}
		}
		c.mu.Unlock()
		if current && err == nil {
			done()
		}
		close(ended)
	}()

	select {
	case url := <-page:
		if !strings.HasPrefix(url, "https://") {
			c.cancel()
			return "", errors.New("claude auth login: no sign-in page")
		}
		c.mu.Lock()
		if c.attempts == attempt {
			c.login.URL = url
		}
		c.mu.Unlock()
		return url, nil
	case <-ended:
		return "", nil // signed in without a page
	case <-time.After(claudePageWait):
		c.cancel()
		return "", errors.New("claude auth login: no sign-in page")
	}
}

func firstNonBlank(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// startClaudeLogin signs in to Claude Code, and has it fetched first when it is not
// there.
func (a *App) startClaudeLogin() (string, error) {
	claude, ok := agentcli.Find("claude")
	if !ok {
		if err := wantAgent("claude-code"); err != nil {
			return "", err
		}
		return "", errors.New(a.t("Claude aboneliği Claude Code ile çalışır ve o şimdi indiriliyor. Birkaç dakika sonra yeniden dene.",
			"A Claude subscription works with Claude Code, which is being fetched now. Try again in a few minutes."))
	}
	url, err := a.claudeCode.startLogin(a.lifecycle(), claude, a.useClaudeCode)
	if err != nil || url == "" {
		return url, err
	}
	goRecover("openClaudePage", func() {
		if err := openClaudePage(url); err != nil {
			logx.Printf("subs: could not open the browser: %v", err)
		}
	})
	return url, nil
}

// wantAgent adds an agent to those that are fetched in the background.
func wantAgent(id string) error {
	s := &firstSetup{agents: []string{id}}
	if raw, err := os.ReadFile(AgentsToFetchPath()); err == nil {
		var waiting []string
		if json.Unmarshal(raw, &waiting) == nil {
			s.agents = append(s.agents, waiting...)
		}
	}
	return s.saveAgents()
}

// useClaudeCode adds Claude Code to the providers. It is not made the active one:
// that would send Memo's own background questions to it.
func (a *App) useClaudeCode() {
	if a.providerCfgMgr == nil {
		return
	}
	for _, p := range a.providerCfgMgr.GetAll() {
		if p.Type == provider.ProviderClaudeCodeCLI && p.Enabled {
			return
		}
	}
	err := a.UpdateProvider(provider.ProviderConfig{Name: claudeCodeName, Type: provider.ProviderClaudeCodeCLI, Model: "claude-code", Enabled: true})
	if err != nil {
		logx.Printf("subs: could not add Claude Code: %v", err)
	}
}

func (a *App) logoutClaude() error {
	claude, ok := agentcli.Find("claude")
	if !ok {
		return nil
	}
	ctx, cancel := context.WithTimeout(a.lifecycle(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, claude, "auth", "logout").CombinedOutput()
	a.claudeCode.forget()
	if err != nil {
		return fmt.Errorf("claude auth logout: %w %s", err, strings.TrimSpace(string(out)))
	}
	for _, p := range a.providerCfgMgr.GetAll() {
		if p.Name == claudeCodeName && p.Type == provider.ProviderClaudeCodeCLI {
			return a.DeleteProvider(p.Type, p.Name)
		}
	}
	return nil
}

// withClaudeCode puts the sign-in of Claude Code into the state of the settings page.
func (a *App) withClaudeCode(ctx context.Context, st models.SubscriptionsState) models.SubscriptionsState {
	st.ThroughOwnProgram = []string{cliproxy.ProviderClaude}
	if !st.Bundled {
		st.Providers = st.ThroughOwnProgram // the only one that works without the sidecar
	}
	if who := a.claudeCode.account(ctx); who.SignedIn {
		st.Accounts = append(st.Accounts, models.SubscriptionAccount{Provider: cliproxy.ProviderClaude, Email: who.Email})
	}
	if login := a.claudeCode.loginState(); login.Provider != "" && !st.Login.Running {
		st.Login = login
	}
	return st
}

// answerWithClaudeCode lets Claude Code answer a new chat when nothing else can: the
// person signed in to it and to no other service.
func (a *App) answerWithClaudeCode(chatID string) string {
	if chatID == "" || !claudeCodeOnly() || a.providerCfgMgr == nil || a.cfg == nil || a.cfg.ActiveProvider != "" || a.cfg.Llama.LastModelPath != "" {
		return chatID
	}
	found := false
	for _, p := range a.providerCfgMgr.GetEnabled() {
		switch p.Type {
		case provider.ProviderClaudeCodeCLI:
			found = true
		case provider.ProviderCodexCLI:
		default:
			return chatID
		}
	}
	if found {
		if err := a.SetChatCLIProvider(chatID, string(provider.ProviderClaudeCodeCLI)); err != nil {
			logx.Printf("subs: %v", err)
		}
	}
	return chatID
}
