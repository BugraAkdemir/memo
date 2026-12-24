// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"memo/internal/agent"
	"memo/internal/bysystem"
	"memo/internal/logx"
	"memo/internal/mcpinstall"
	"memo/internal/mcpserver"
	"memo/internal/replcli"
)

// runMCPCommand implements `memo mcp …` (docs/plans/PLAN_mcp_server.md):
//
//	memo mcp [serve]                 stdio bridge an agent spawns (Codex, agy…)
//	memo mcp status|enable|disable   the server switch
//	memo mcp setup|install|uninstall connect agents (cli_mcp_install.go)
//	memo mcp doctor                  what is wrong and how to fix it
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
	port := fs.Int("port", bysystem.Port(), "Backend port")
	token := fs.String("token", "", "MCP client token for serve (default: $MEMO_MCP_TOKEN)")
	groups := fs.String("groups", "", "Comma-separated tool groups for client create (default: web,memory,calendar,skills)")
	addGroups := fs.String("add-groups", "", "client update: comma-separated groups to add to the current ones (e.g. memory_write)")
	memScope := fs.String("memory", "", "client create/install: memory outside Memo projects — general (default) or all (every project, labelled)")
	noStart := fs.Bool("no-start", false, "serve: do not start a backend when none is running")
	noSkill := fs.Bool("no-skill", false, "install: do not write the 'using Memo' agent skill")
	yes := fs.Bool("yes", false, "setup: accept every default without asking")
	flagArgs, positional := splitFlagsAndPositional(args, map[string]bool{"no-start": true, "no-skill": true, "yes": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	emptyGroups := false
	fs.Visit(func(f *flag.Flag) { emptyGroups = emptyGroups || f.Name == "groups" && len(splitCSV(*groups)) == 0 })
	if emptyGroups {
		// Not the same as leaving it out, which gives the default groups.
		fmt.Fprintln(os.Stderr, "--groups en az bir grup ister / --groups needs at least one group")
		return 1
	}

	switch verb {
	case "serve":
		return mcpServeCmd(*port, firstNonEmpty(*token, os.Getenv("MEMO_MCP_TOKEN")), !*noStart)
	case "setup":
		return mcpSetup(*port, *yes, os.Stdin, os.Stdout)
	case "doctor":
		return mcpDoctorCmd(*port)
	case "follow":
		return mcpFollowCmd(*port)
	case "install", "uninstall":
		if verb == "install" && len(positional) == 0 {
			fmt.Fprintf(os.Stderr, "kullanım / usage: memo mcp install <%s>... [--groups ...] [--memory general|all] [--no-skill]\n", strings.Join(mcpinstall.Names(), "|"))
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
			return mcpUninstallCmd(ictx, c, *port, positional, os.Stdout)
		}
		return mcpInstallCmd(ictx, c, *port, positional, mcpinstall.Options{Groups: splitCSV(*groups), Scope: *memScope, Skill: !*noSkill}, os.Stdout)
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
			fmt.Printf("── %s  (%s, %d sn kaldı / %d s left)\n%s\n\n", ap.ID, ap.CreatedAt.Local().Format("15:04:05"), ap.ExpiresIn, ap.ExpiresIn, ap.Message)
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
				fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp client create <ad/name> [--groups web,memory] [--memory general|all]")
				return 1
			}
			return mcpClientCreateCmd(ctx, client, *port, positional[0], splitCSV(*groups), *memScope)
		case "list":
			return mcpStatusCmd(ctx, client)
		case "update":
			if len(positional) == 0 || (*groups == "" && *addGroups == "" && *memScope == "") {
				fmt.Fprintln(os.Stderr, "kullanım / usage: memo mcp client update <id|ad/name>... [--groups ...] [--add-groups memory_write] [--memory general|all]")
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
  memo mcp client create <name> [--groups web,memory,calendar,skills,memory_write,dev,mail,messages,contacts,media,ask,actions,settings,system] [--memory general|all]
      --memory: Memo projesi dışındaki hafıza / memory outside Memo projects
      hafızaya hiç erişmesin / no memory at all: --groups web,calendar,skills
  memo mcp client list
  memo mcp client update <id|name>... [--groups ...] [--add-groups memory_write] [--memory general|all]
      var olan istemcinin izinlerini değiştirir, token aynı kalır / changes an existing client's access, same token
      (kaldırılan izin hemen biter; yeni araçlar ajan yeniden başlayınca gelir /
       a removed right ends at once; new tools appear once the agent restarts)
  memo mcp client delete <id>
  memo mcp setup [--yes]
      ajanları bulup bağlayan sihirbaz / wizard that finds and connects your agents
  memo mcp doctor
      ajan ile Memo arasında ne çalışmıyor, nasıl düzelir / what does not work between an agent and Memo, and the fix
  memo mcp install <claude-code|codex|antigravity|cursor|vscode|gemini|windsurf|opencode|zed>... [--groups ...] [--memory general|all] [--no-skill]
      bağlı ajanda yeniden çalıştırmak bağlantıyı onarır / run it again to repair a connection
  memo mcp uninstall [agent...]
      yalnız install'un yazdıklarını geri alır / undoes only what install wrote
  memo mcp follow
      kurulumda seçilen ajanları indirir, yeni gelenleri bir kez bağlar / fetches the agents chosen in the setup, connects each new one once
  memo mcp approvals | approve <id> | deny <id>
      actions grubundaki çağrılar için onay / approve calls from the actions group
`)
}

func mcpDoctorCmd(port int) int {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	sctx, scancel := context.WithTimeout(ctx, time.Second)
	wasRunning := replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port)).Status(sctx) == nil
	scancel()
	c, err := ensureBackendRunning(port)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	folder, _ := os.Getwd()
	return mcpDoctor(ctx, c, port, folder, wasRunning, os.Stdout)
}

// mcpServeCmd is the stdio bridge. Everything it prints goes to stderr:
// stdout belongs to the MCP protocol the spawning agent is reading.
func mcpServeCmd(port int, token string, autoStart bool) int {
	logx.SetOutput(os.Stderr)
	if token == "" {
		fmt.Fprintln(os.Stderr, "memo mcp: token yok / no token. `memo mcp client create <name>` ile oluşturun ve MEMO_MCP_TOKEN olarak verin / create one with `memo mcp client create <name>` and pass it as MEMO_MCP_TOKEN.")
		return 2
	}

	refreshMCPSkills()

	client := replcli.NewClient(fmt.Sprintf("http://127.0.0.1:%d", port))
	if !autoStart {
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
	// one bridgeStarter spawns) stays up exactly while an agent is
	// connected, and goes away on its own afterwards. The bridge attaches
	// again whenever it opens a session with a restarted backend; the ticker
	// is the heartbeat.
	attached := &bridgeAttachment{client: client}
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				attached.refresh(ctx)
			}
		}
	}()
	defer attached.release()

	endpoint := fmt.Sprintf("http://127.0.0.1:%d/mcp", port)
	// An agent starts its stdio servers in its workspace; passing that on
	// lets Memo keep a Memo project's memory isolated even for clients
	// without MCP roots support (Codex).
	workdir, _ := os.Getwd()
	exe, _ := os.Executable()
	starter := newBridgeStarter(client, port, autoStart, exe)
	system := agent.NewSystemToolFor("")
	cfg := mcpserver.BridgeConfig{
		Remote:    mcpserver.RemoteTransport(endpoint, token, workdir),
		Ensure:    starter.ensure,
		OnSession: attached.refresh,
		Version:   strings.TrimSpace(versionFile),
		RunSystem: func(ctx context.Context, c mcpserver.SystemCall) (string, error) {
			return system.Run(ctx, c.Client, c.Tool, c.Args)
		},
	}
	if !starter.autoStart {
		cfg.LookAgain = 3 * time.Second
	}
	err := mcpserver.Bridge(ctx, &mcp.StdioTransport{}, cfg)
	if err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "memo mcp:", explainMCPError(err))
		return 1
	}
	return 0
}

// isAppImageCopy reports whether exe is the copy of the program an AppImage
// leaves in ~/.memo/bin for connected agents (run_memo.sh). The engines stay in
// the AppImage. A Memo started from the copy would hold the port, and the app,
// once opened, would join it and have no local models and no subscriptions. So
// that bridge waits for the app.
func isAppImageCopy(exe string) bool {
	memoHome := filepath.Dir(filepath.Dir(exe))
	if filepath.Base(memoHome) != ".memo" || filepath.Base(filepath.Dir(exe)) != "bin" {
		return false
	}
	_, err := os.Stat(filepath.Join(memoHome, "binaries"))
	return errors.Is(err, os.ErrNotExist)
}

// bridgeStarter gets a backend running for the bridge without ever waiting:
// the bridge keeps answering its agent and asks again.
type bridgeStarter struct {
	autoStart bool
	running   func(context.Context) bool
	spawn     func() error
	now       func() time.Time

	seen      bool // a backend has answered before
	downSince time.Time
	spawned   time.Time
}

const (
	// bridgeRestartGrace is how long a backend that went away may come back
	// on its own: an update or the desktop app restarts its own backend, and
	// one started here would take its port.
	bridgeRestartGrace = 6 * time.Second
	// bridgeSpawnAgain is when a backend that was started but never answered
	// is given up on. A slow computer needs its time, and a second process
	// next to a starting one only makes it slower.
	bridgeSpawnAgain = 90 * time.Second
)

func newBridgeStarter(client *replcli.Client, port int, autoStart bool, exe string) *bridgeStarter {
	return &bridgeStarter{
		autoStart: autoStart && !isAppImageCopy(exe),
		running:   func(ctx context.Context) bool { return client.Status(ctx) == nil },
		spawn:     func() error { _, err := startBackend(port); return err },
		now:       time.Now,
	}
}

// ensure is mcpserver.BridgeConfig.Ensure (called one at a time).
func (s *bridgeStarter) ensure(ctx context.Context) error {
	sctx, cancel := context.WithTimeout(ctx, time.Second)
	up := s.running(sctx)
	cancel()
	if up {
		s.seen = true
		s.downSince, s.spawned = time.Time{}, time.Time{}
		return nil
	}
	if !s.autoStart {
		return errors.New("Memo is not running")
	}
	now := s.now()
	if s.downSince.IsZero() {
		s.downSince = now
	}
	if s.seen && now.Sub(s.downSince) < bridgeRestartGrace {
		return errors.New("Memo is restarting")
	}
	if s.spawned.IsZero() || now.Sub(s.spawned) >= bridgeSpawnAgain {
		s.spawned = now
		if err := s.spawn(); err != nil {
			fmt.Fprintln(os.Stderr, "memo mcp:", err)
			return err
		}
	}
	return errors.New("Memo is starting")
}

// bridgeAttachment keeps the bridge registered with whichever backend is
// running.
type bridgeAttachment struct {
	client *replcli.Client
	mu     sync.Mutex
	id     string
	done   bool
}

// refresh sends a heartbeat, or registers when the backend does not know
// the bridge (first contact, or a restarted backend).
func (r *bridgeAttachment) refresh(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.done {
		return
	}
	hctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if r.id != "" && r.client.HeartbeatClient(hctx, r.id) == nil {
		return
	}
	if id, err := r.client.RegisterClient(hctx); err == nil {
		r.id = id
	}
}

func (r *bridgeAttachment) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done = true
	if r.id == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = r.client.UnregisterClient(ctx, r.id)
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
		used := "hiç kullanılmadı / never used"
		if cl.LastUsedAt != nil {
			used = "son kullanım / last used " + cl.LastUsedAt.Local().Format("2006-01-02 15:04")
		}
		fmt.Printf("  %s  %-20s  [%s]  memory:%s  %s\n", cl.ID, cl.Name, strings.Join(cl.Groups, ","), cl.MemoryScope, used)
	}
	return 0
}

// mcpClientUpdateCmd changes the groups and/or memory scope of existing
// clients, named by id or by name. groups replaces the current groups;
// add is merged into them. Tokens stay the same, so the agents' configs
// need no change. A removed right ends at once; new tools need a restart of
// the agent, which lists tools only when it connects.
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
		fmt.Println("Kaldırılan izinler hemen geçerli; yeni araçlar için ajanı yeniden başlat / removed rights apply at once; restart the agent to get new tools")
	}
	return code
}

func mcpClientCreateCmd(ctx context.Context, c *replcli.Client, port int, name string, groups []string, memoryScope string) int {
	cl, token, url, err := c.CreateMCPClient(ctx, name, groups, memoryScope)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hata / error:", err)
		return 1
	}
	fmt.Printf("İstemci / client: %s (%s) [%s] hafıza / memory: %s\n", cl.Name, cl.ID, strings.Join(cl.Groups, ","), cl.MemoryScope)
	fmt.Println("Token yalnız bu kez gösterilir / the token is shown only this once:")
	fmt.Println("  " + token)
	fmt.Println()
	if in, err := newMCPInstaller(c, port); err == nil {
		fmt.Print(formatSnippets(in.Snippets(token), url, token))
	}
	if st, err := c.GetMCPStatus(ctx); err == nil && !st.Enabled {
		fmt.Println("\nNot: MCP sunucusu kapalı, açmak için / the MCP server is off, turn it on with: memo mcp enable")
	}
	return 0
}

// formatSnippets is the copy-paste setup for each agent, for a client that was
// created by hand.
func formatSnippets(all []mcpinstall.Snippet, url, token string) string {
	var b strings.Builder
	for _, s := range all {
		b.WriteString(s.Label)
		if s.File != "" {
			fmt.Fprintf(&b, " (%s)", s.File)
		}
		fmt.Fprintf(&b, ":\n  %s\n\n", strings.ReplaceAll(s.Text, "\n", "\n  "))
	}
	fmt.Fprintf(&b, "Diğer ajanlar / any other agent (HTTP): %s, Authorization: Bearer %s\n", url, token)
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
