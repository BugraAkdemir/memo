// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/logx"
	"memo/internal/mcpserver"
	"memo/internal/replcli"
)

// runMCPCommand implements `memo mcp …` (docs/plans/PLAN_mcp_server.md):
//
//	memo mcp [serve]                 stdio bridge an agent spawns (Codex, agy…)
//	memo mcp status|enable|disable   the server switch
//	memo mcp client create <name> [--groups web]
//	memo mcp client list
//	memo mcp client delete <id>
//
// The bridge needs a client token: --token, or MEMO_MCP_TOKEN (preferred —
// a flag shows up in process listings).
func runMCPCommand(args []string) int {
	verb := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	sub := ""
	if verb == "client" {
		if len(args) == 0 || strings.HasPrefix(args[0], "-") {
			printMCPUsage()
			return 1
		}
		sub, args = args[0], args[1:]
	}

	fs := flag.NewFlagSet("mcp "+verb, flag.ContinueOnError)
	fs.Usage = printMCPUsage
	port := fs.Int("port", 8090, "Backend port")
	token := fs.String("token", "", "MCP client token for serve (default: $MEMO_MCP_TOKEN)")
	groups := fs.String("groups", "", "Comma-separated tool groups for client create (default: web,memory,calendar,skills)")
	addGroups := fs.String("add-groups", "", "client update: comma-separated groups to add to the current ones (e.g. memory_write)")
	memScope := fs.String("memory", "", "client create/install: memory — none (default), general (outside projects) or all (every project, labelled)")
	noStart := fs.Bool("no-start", false, "serve: do not start a backend when none is running")
	noSkill := fs.Bool("no-skill", false, "install: do not write the 'using Memo' agent skill")
	yes := fs.Bool("yes", false, "setup: accept every default without asking")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{"no-start": true, "no-skill": true, "yes": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}

	switch verb {
	case "serve":
		return mcpServeCmd(*port, firstNonEmpty(*token, os.Getenv("MEMO_MCP_TOKEN")), !*noStart)
	case "setup":
		return mcpSetup(*port, *yes, os.Stdin, os.Stdout)
	case "install", "uninstall":
		if verb == "install" && len(positional) == 0 {
			fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp install <claude-code|codex|agy>... [--groups ...] [--memory none|general|all] [--no-skill]")
			return 1
		}
		c, err := ensureBackendRunning(*port)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		ictx, icancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer icancel()
		if verb == "uninstall" {
			if err := mcpUninstall(ictx, c, positional, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "hata / error:", err)
				return 1
			}
			return 0
		}
		code := 0
		for _, agent := range positional {
			if err := mcpInstall(ictx, c, agent, *port, splitCSV(*groups), *memScope, !*noSkill, os.Stdout); err != nil {
				fmt.Fprintf(os.Stderr, "✗ %s: %v\n", agent, err)
				code = 1
			}
		}
		// Connecting an agent to a server that is off would leave it with a
		// tool list that fails on the first call; install says what it wants.
		if code == 0 {
			if st, err := c.GetMCPStatus(ictx); err == nil && !st.Enabled {
				if err := c.SetMCPEnabled(ictx, true); err != nil {
					fmt.Fprintln(os.Stderr, "hata / error: MCP sunucusu açılamadı / could not turn the MCP server on:", err)
					return 1
				}
				fmt.Println("MCP sunucusu açıldı / MCP server enabled")
			}
		}
		return code
	}

	// Pending approvals live only in a running backend, so those verbs never
	// start one; everything else edits or reads Memo's settings and does.
	var client *replcli.Client
	switch verb {
	case "approvals", "approve", "deny":
		client = replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", *port))
	default:
		c, err := ensureBackendRunning(*port)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		client = c
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	switch verb {
	case "status":
		return mcpStatusCmd(ctx, client)
	case "enable", "disable":
		if err := client.SetMCPEnabled(ctx, verb == "enable"); err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		fmt.Printf("MCP sunucusu %s / MCP server %sd\n", map[bool]string{true: "açık", false: "kapalı"}[verb == "enable"], verb)
		return 0
	case "approvals":
		list, err := client.ListMCPApprovals(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		if len(list) == 0 {
			fmt.Println("bekleyen onay yok / no pending approvals")
		}
		for _, ap := range list {
			fmt.Printf("── %s  (%s)\n%s\n\n", ap.ID, ap.CreatedAt.Local().Format("15:04:05"), ap.Message)
		}
		return 0
	case "approve", "deny":
		if len(positional) != 1 {
			fmt.Fprintf(os.Stderr, "kullanım / usage: memo mcp %s <id>\n", verb)
			return 1
		}
		if err := client.ResolveMCPApproval(ctx, positional[0], verb == "approve"); err != nil {
			fmt.Fprintln(os.Stderr, "hata / error:", err)
			return 1
		}
		fmt.Println(map[bool]string{true: "Onaylandı / approved", false: "Reddedildi / denied"}[verb == "approve"])
		return 0
	case "client":
		switch sub {
		case "create":
			if len(positional) != 1 {
				fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp client create <ad/name> [--groups web,memory] [--memory none|general|all]")
				return 1
			}
			return mcpClientCreateCmd(ctx, client, positional[0], splitCSV(*groups), *memScope)
		case "list":
			return mcpStatusCmd(ctx, client)
		case "update":
			if len(positional) == 0 || (*groups == "" && *addGroups == "" && *memScope == "") {
				fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp client update <id|ad/name>... [--groups ...] [--add-groups memory_write] [--memory none|general|all]")
				return 1
			}
			return mcpClientUpdateCmd(ctx, client, positional, splitCSV(*groups), splitCSV(*addGroups), *memScope)
		case "delete":
			if len(positional) != 1 {
				fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp client delete <id>")
				return 1
			}
			if err := client.DeleteMCPClient(ctx, positional[0]); err != nil {
				fmt.Fprintln(os.Stderr, "hata / error:", err)
				return 1
			}
			fmt.Println("İstemci silindi, token artık geçersiz / client deleted, its token no longer works")
			return 0
		}
	}
	printMCPUsage()
	return 1
}

func printMCPUsage() {
	fmt.Fprint(os.Stderr, `kullanım / usage:
  memo mcp [serve] [--port 8090] [--token T] [--no-start]
      stdio MCP köprüsü; ajanın başlattığı komut / stdio bridge an agent spawns
      token: --token veya / or MEMO_MCP_TOKEN
  memo mcp status | enable | disable [--port 8090]
  memo mcp client create <name> [--groups web,memory,calendar,skills,memory_write,dev,mail,messages,contacts,media,ask,actions,settings] [--memory none|general|all]
      --memory: Memo projesi dışındaki hafıza / memory outside Memo projects
  memo mcp client list
  memo mcp client update <id|name>... [--groups ...] [--add-groups memory_write] [--memory none|general|all]
      var olan istemcinin izinlerini değiştirir, token aynı kalır / changes an existing client's access, same token
      (ajanı yeniden başlatınca geçerli / applies once the agent restarts)
  memo mcp client delete <id>
  memo mcp setup [--yes]
      ajanları bulup bağlayan sihirbaz / wizard that finds and connects your agents
  memo mcp install <claude-code|codex|agy>... [--groups ...] [--memory none|general|all] [--no-skill]
  memo mcp uninstall [agent...]
      yalnız install'un yazdıklarını geri alır / undoes only what install wrote
  memo mcp approvals | approve <id> | deny <id>
      actions grubundaki çağrılar için onay / approve calls from the actions group
`)
}

// mcpServeCmd is the stdio bridge. Everything it prints goes to stderr:
// stdout belongs to the MCP protocol the spawning agent is reading.
func mcpServeCmd(port int, token string, autoStart bool) int {
	logx.SetOutput(os.Stderr)
	if token == "" {
		fmt.Fprintln(os.Stderr, "memo mcp: token yok / no token. `memo mcp client create <name>` ile oluşturun ve MEMO_MCP_TOKEN olarak verin / create one with `memo mcp client create <name>` and pass it as MEMO_MCP_TOKEN.")
		return 2
	}

	var client *replcli.Client
	if autoStart {
		c, err := ensureBackendRunning(port)
		if err != nil {
			fmt.Fprintln(os.Stderr, "memo mcp:", err)
			return 1
		}
		client = c
	} else {
		client = replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port))
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err := client.Status(ctx)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "memo mcp: %d portunda Memo çalışmıyor / Memo is not running on port %d\n", port, port)
			return 1
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Attach as a client so a backend started with --auto-shutdown (the
	// one ensureBackendRunning spawns) stays up exactly while an agent is
	// connected, and goes away on its own afterwards.
	if id, err := client.RegisterClient(ctx); err == nil {
		go func() {
			t := time.NewTicker(30 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-t.C:
					hctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					_ = client.HeartbeatClient(hctx, id)
					cancel()
				}
			}
		}()
		defer func() {
			uctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			_ = client.UnregisterClient(uctx, id)
		}()
	}

	endpoint := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	// An agent starts its stdio servers in its workspace; passing that on
	// lets Memo keep a Memo project's memory isolated even for clients
	// without MCP roots support (Codex).
	workdir, _ := os.Getwd()
	err := mcpserver.Bridge(ctx, &mcp.StdioTransport{}, mcpserver.RemoteTransport(endpoint, token, workdir))
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "memo mcp:", explainMCPError(err))
		return 1
	}
	return 0
}

// explainMCPError turns the two failures a user can fix into a sentence
// that says how.
func explainMCPError(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Service Unavailable") || strings.Contains(msg, "503"):
		return "Memo'nun MCP sunucusu kapalı; `memo mcp enable` / Memo's MCP server is off; run `memo mcp enable` (" + msg + ")"
	case strings.Contains(msg, "Unauthorized") || strings.Contains(msg, "401"):
		return "token geçersiz veya silinmiş / the token is invalid or was revoked (" + msg + ")"
	}
	return msg
}

func mcpStatusCmd(ctx context.Context, c *replcli.Client) int {
	st, err := c.GetMCPStatus(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	fmt.Printf("MCP: %s  %s\n", map[bool]string{true: "açık / on", false: "kapalı / off"}[st.Enabled], st.URL)
	fmt.Printf("gruplar / groups: %s\n", strings.Join(st.Groups, ", "))
	if len(st.Clients) == 0 {
		fmt.Println("istemci yok / no clients")
	}
	for _, cl := range st.Clients {
		fmt.Printf("  %s  %-20s  [%s]  memory:%s  %s\n", cl.ID, cl.Name, strings.Join(cl.Groups, ","), cl.MemoryScope, cl.CreatedAt.Local().Format("2006-01-02 15:04"))
	}
	return 0
}

// mcpClientUpdateCmd changes the groups and/or memory scope of existing
// clients, named by id or by name. groups replaces the current groups;
// add is merged into them. Tokens stay the same, so the agents' configs
// need no change — only a restart, for the new tool list.
func mcpClientUpdateCmd(ctx context.Context, c *replcli.Client, targets, groups, add []string, memoryScope string) int {
	st, err := c.GetMCPStatus(ctx)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	code := 0
	for _, t := range targets {
		i := slices.IndexFunc(st.Clients, func(cl replcli.MCPClientInfo) bool { return cl.ID == t })
		if i < 0 {
			i = slices.IndexFunc(st.Clients, func(cl replcli.MCPClientInfo) bool { return cl.Name == t })
		}
		if i < 0 {
			fmt.Fprintf(os.Stderr, "✗ %s: böyle istemci yok / no such client (memo mcp client list)\n", t)
			code = 1
			continue
		}
		cur := st.Clients[i]
		var next []string // nil: keep the current groups
		if len(groups) > 0 {
			next = slices.Clone(groups)
		}
		if len(add) > 0 {
			if next == nil {
				next = slices.Clone(cur.Groups)
			}
			next = append(next, add...)
		}
		cl, err := c.UpdateMCPClient(ctx, cur.ID, next, memoryScope)
		if err != nil {
			fmt.Fprintf(os.Stderr, "✗ %s: %v\n", t, err)
			code = 1
			continue
		}
		fmt.Printf("✓ %s (%s) [%s] hafıza / memory: %s\n", cl.Name, cl.ID, strings.Join(cl.Groups, ","), cl.MemoryScope)
	}
	if code == 0 {
		fmt.Println("Ajanı yeniden başlat, yeni araç listesi o zaman gelir / restart the agent to get the new tool list")
	}
	return code
}

func mcpClientCreateCmd(ctx context.Context, c *replcli.Client, name string, groups []string, memoryScope string) int {
	cl, token, url, err := c.CreateMCPClient(ctx, name, groups, memoryScope)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		exe = "memo"
	}
	fmt.Printf("İstemci / client: %s (%s) [%s] hafıza / memory: %s\n", cl.Name, cl.ID, strings.Join(cl.Groups, ","), cl.MemoryScope)
	fmt.Println("Token yalnız bu kez gösterilir / the token is shown only this once:")
	fmt.Println("  " + token)
	fmt.Println()
	fmt.Print(mcpConfigSnippets(exe, url, token))
	if st, err := c.GetMCPStatus(ctx); err == nil && !st.Enabled {
		fmt.Println("\nNot: MCP sunucusu kapalı, açmak için / the MCP server is off, turn it on with: memo mcp enable")
	}
	return 0
}

// mcpConfigSnippets is the copy-paste setup for each agent
// (PLAN_mcp_server.md §6, formats checked against each client's docs).
func mcpConfigSnippets(exe, url, token string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Claude Code:\n  claude mcp add --transport http memo %s --header \"Authorization: Bearer %s\"\n\n", url, token)
	// The stdio form also pins the data directory, like install does
	// (bridgeEnv): the agent may start the bridge from any folder.
	env := bridgeEnv(token)
	fmt.Fprintf(&b, "Codex (~/.codex/config.toml):\n  [mcp_servers.memo]\n  command = %q\n  args = [\"mcp\"]\n  env = { MEMO_DATA_DIR = %q, MEMO_MCP_TOKEN = %q }\n\n", exe, env["MEMO_DATA_DIR"], token)
	fmt.Fprintf(&b, "Antigravity (~/.gemini/config/mcp_config.json):\n  {\"mcpServers\": {\"memo\": {\"serverUrl\": %q, \"headers\": {\"Authorization\": \"Bearer %s\"}}}}\n", url, token)
	return b.String()
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
