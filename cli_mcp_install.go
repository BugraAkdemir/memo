// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"memo/internal/config"
	"memo/internal/mcpinstall"
	"memo/internal/replcli"
)

// `memo mcp install|uninstall|setup` (PLAN_mcp_server.md §10): connect an
// agent to Memo in one step. The work is done by internal/mcpinstall, which
// the desktop app uses too.

func mcpInstallsPath() string { return filepath.Join(config.ConfigDir(), "mcp-installs.json") }

// newMCPInstaller is a variable so tests never touch the user's real agents.
var newMCPInstaller = func(c *replcli.Client, port int) (*mcpinstall.Installer, error) {
	return mcpinstall.New(cliClients{c}, mcpInstallsPath(), config.DataDir(), port)
}

// cliClients manages MCP clients over the backend's API.
type cliClients struct{ c *replcli.Client }

func (m cliClients) CreateClient(ctx context.Context, name string, groups []string, scope string) (mcpinstall.Client, string, error) {
	cl, token, _, err := m.c.CreateMCPClient(ctx, name, groups, scope)
	return mcpinstall.Client{ID: cl.ID, Groups: cl.Groups, Scope: cl.MemoryScope}, token, err
}

func (m cliClients) DeleteClient(ctx context.Context, id string) error {
	return m.c.DeleteMCPClient(ctx, id)
}

func (m cliClients) ClientByID(ctx context.Context, id string) (mcpinstall.Client, bool, error) {
	st, err := m.c.GetMCPStatus(ctx)
	if err != nil {
		return mcpinstall.Client{}, false, err
	}
	i := slices.IndexFunc(st.Clients, func(cl replcli.MCPClientInfo) bool { return cl.ID == id })
	if i < 0 {
		return mcpinstall.Client{}, false, nil
	}
	return mcpinstall.Client{ID: id, Groups: st.Clients[i].Groups, Scope: st.Clients[i].MemoryScope}, true, nil
}

// printInstalled says what an install did, and what is left to do.
func printInstalled(out io.Writer, r mcpinstall.Result) {
	fmt.Fprintf(out, "✓ %s → memo (%s) [%s]", r.Label, r.ClientID, strings.Join(r.Groups, ","))
	if r.SkillFile != "" {
		fmt.Fprintf(out, " + skill %s", r.SkillFile)
	}
	fmt.Fprintln(out)
	if r.Note != "" {
		fmt.Fprintln(out, "  skill:", r.Note)
	}
	if m := r.Manual; m != nil {
		fmt.Fprintf(out, "  ! Memo bu dosyaya yazmadı (%s).\n    Şunu elle ekle / Memo did not write to this file; add this yourself:\n    %s\n\n%s\n\n", m.Reason, m.File, m.Snippet)
	}
}

// mcpInstallCmd connects the named agents and turns the server on if at least
// one of them was connected.
func mcpInstallCmd(ctx context.Context, c *replcli.Client, port int, names []string, o mcpinstall.Options, out io.Writer) int {
	in, err := newMCPInstaller(c, port)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	code, connected := 0, 0
	for _, name := range names {
		r, err := in.Install(ctx, name, o)
		if err != nil {
			fmt.Fprintf(out, "✗ %s: %v\n", name, err)
			code = 1
			continue
		}
		connected++
		printInstalled(out, r)
	}
	if connected == 0 {
		return code
	}
	// Connecting an agent to a server that is off would leave it with a
	// tool list that fails on the first call; install says what it wants.
	if st, err := c.GetMCPStatus(ctx); err == nil && !st.Enabled {
		if err := c.SetMCPEnabled(ctx, true); err != nil {
			fmt.Fprintln(out, "hata / error: MCP sunucusu açılamadı / could not turn the MCP server on:", err)
			return 1
		}
		fmt.Fprintln(out, "MCP sunucusu açıldı / MCP server enabled")
	}
	fmt.Fprintln(out, "Açık olan ajanı yeniden başlat / restart the agent if it is running.")
	return code
}

// mcpUninstallCmd disconnects the named agents (all when names is empty).
func mcpUninstallCmd(ctx context.Context, c *replcli.Client, port int, names []string, out io.Writer) int {
	in, err := newMCPInstaller(c, port)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	removed, err := in.Uninstall(ctx, names)
	code := 0
	for _, r := range removed {
		if r.Err != nil {
			fmt.Fprintf(out, "✗ %s: %v\n", r.Label, r.Err)
			code = 1
			continue
		}
		fmt.Fprintf(out, "✓ %s: bağlantı kaldırıldı / disconnected\n", r.Label)
		for _, note := range r.Notes {
			fmt.Fprintln(out, "  -", note)
		}
	}
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	if len(removed) == 0 {
		fmt.Fprintln(out, "Bağlı ajan yok, kaldırılacak bir şey bulunamadı / no such agent is connected, nothing to remove")
	}
	return code
}

// mcpSetup is the terminal wizard for people who use Memo only through
// their agents (§10.6): turn MCP on, pick agents, connect.
func mcpSetup(port int, assumeYes bool, in io.Reader, out io.Writer) int {
	client, err := ensureBackendRunning(port)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Attach for the duration of the wizard so a backend it started goes
	// away on its own afterwards (see mcpServeCmd).
	if id, err := client.RegisterClient(ctx); err == nil {
		defer func() { _ = client.UnregisterClient(context.Background(), id) }()
	}
	return mcpSetupWith(ctx, client, port, assumeYes, in, out)
}

func mcpSetupWith(ctx context.Context, client *replcli.Client, port int, assumeYes bool, in io.Reader, out io.Writer) int {
	installer, err := newMCPInstaller(client, port)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	r := bufio.NewReader(in)
	ask := func(q string) bool { // Enter means yes
		if assumeYes {
			return true
		}
		fmt.Fprintf(out, "%s [Y/n] ", q)
		line, err := r.ReadString('\n')
		if err != nil && line == "" {
			return false // no terminal to answer from
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "", "y", "yes", "e", "evet":
			return true
		}
		return false
	}

	fmt.Fprintln(out, "Memo MCP kurulumu / setup")
	if err := client.SetMCPEnabled(ctx, true); err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	fmt.Fprintln(out, "✓ MCP sunucusu açık / MCP server on")
	fmt.Fprintln(out, "  Bağlanan ajan web'de arar, takvimini görür, genel hafızanı okur ve oraya yazar.")
	fmt.Fprintln(out, "  A connected agent can search the web, see your calendar, and read and add to your general memory.")
	fmt.Fprintln(out, "  İzinler / permissions: memo mcp client update <id> --groups ...")

	states, err := installer.States(ctx)
	if err != nil {
		fmt.Fprintln(out, "hata / error:", err)
		return 1
	}
	withSkill, asked := false, false
	connected, failed := 0, 0
	for _, st := range states {
		if st.Connected && st.Problem == "" {
			fmt.Fprintf(out, "✓ %s: zaten bağlı / already connected\n", st.Label)
			connected++
			continue
		}
		if !ask(fmt.Sprintf("%s bağlansın mı? / Connect %s?", st.Label, st.Label)) {
			continue
		}
		if a := st.Agent; !asked && (a == "claude-code" || a == "codex") {
			withSkill, asked = ask("  Ajan Memo'yu ne zaman kullanacağını bilsin diye küçük bir skill kurulsun mu? / Install a small skill that tells the agent when to use Memo?"), true
		}
		res, err := installer.Install(ctx, st.Agent, mcpinstall.Options{Skill: withSkill})
		if err != nil {
			fmt.Fprintf(out, "✗ %s: %v\n", st.Label, err)
			failed++
			continue
		}
		printInstalled(out, res)
		connected++
	}
	switch {
	case failed > 0:
		return 1
	case len(states) == 0:
		fmt.Fprintf(out, "Bağlanacak ajan bulunamadı / no agent found. Tanınanlar / known: %s.\nElle / by hand: memo mcp client create <name>\n", strings.Join(mcpinstall.Names(), ", "))
	case connected == 0:
		fmt.Fprintln(out, "Hiçbir ajan bağlanmadı. Soruları terminalde yanıtla ya da --yes ver / no agent was connected. Answer the questions in a terminal, or pass --yes.")
	default:
		fmt.Fprintln(out, "\nTamam. Ajanı yeniden başlat ve sor: \"Memo benim hakkımda ne biliyor?\"\nDone. Restart the agent and ask: \"What does Memo know about me?\"")
	}
	return 0
}

// refreshMCPSkills updates the installed skills after an update of Memo. It
// runs with every bridge an agent starts, so it must stay silent and quick.
func refreshMCPSkills() {
	if err := mcpinstall.RefreshSkills(mcpInstallsPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(os.Stderr, "memo mcp: skill:", err)
	}
}
