// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"memo/internal/agent"
	"memo/internal/agent/tools"
	"memo/internal/config"
	"memo/internal/mcpserver"
	"memo/internal/memory"
	"memo/internal/provider"
	"memo/internal/remoteauth"
)

// mcpBackend adapts App to mcpserver.Backend. A separate type rather than
// methods on App so the MCP-facing names (Enabled, CallTool…) do not leak
// into App's already very wide method set.
type mcpBackend struct{ a *App }

var _ mcpserver.Backend = mcpBackend{}

// MCPHandler returns the http.Handler for /mcp, built once. The webserver
// mounts it behind a loopback-only gate (handlers_mcp.go).
func (a *App) MCPHandler() http.Handler {
	a.mcpOnce.Do(func() {
		a.mcpHandler = mcpserver.NewHandler(mcpBackend{a})
	})
	return a.mcpHandler
}

func (b mcpBackend) Enabled() bool {
	b.a.cfgMu.RLock()
	defer b.a.cfgMu.RUnlock()
	return b.a.cfg.MCP.Enabled
}

func (b mcpBackend) Authenticate(token string) (mcpserver.Client, bool) {
	b.a.cfgMu.RLock()
	defer b.a.cfgMu.RUnlock()
	for _, c := range b.a.cfg.MCP.Clients {
		if remoteauth.VerifyTokenHash(c.TokenHash, token) {
			return mcpClient(c), true
		}
	}
	return mcpserver.Client{}, false
}

// MCPTokenValid lets the web server know the token of a connected agent.
func (a *App) MCPTokenValid(token string) bool {
	_, ok := mcpBackend{a}.Authenticate(token)
	return ok
}

func (b mcpBackend) ClientByID(id string) (mcpserver.Client, bool) {
	b.a.cfgMu.RLock()
	defer b.a.cfgMu.RUnlock()
	for _, c := range b.a.cfg.MCP.Clients {
		if c.ID == id {
			return mcpClient(c), true
		}
	}
	return mcpserver.Client{}, false
}

func mcpClient(c config.MCPClient) mcpserver.Client {
	return mcpserver.Client{ID: c.ID, Name: c.Name, Groups: slices.Clone(c.Groups), MemoryScope: c.MemoryScope}
}

func (b mcpBackend) ToolSpec(name string) (mcpserver.ToolSpec, bool) {
	if b.a.agentExecutor == nil {
		return mcpserver.ToolSpec{}, false
	}
	def, ok := b.a.agentExecutor.Registry().Get(name)
	if !ok || def.SkillOwner != "" {
		return mcpserver.ToolSpec{}, false
	}
	return mcpserver.ToolSpec{
		Name:        def.Name,
		Description: def.Description,
		InputSchema: def.Parameters,
		ReadOnly:    def.DangerLevel == agent.Safe,
	}, true
}

// errMCPNotApproved: a tool that is not agent.Safe runs for an MCP client
// only with the user's approval for that very call (mcpserver.approve,
// marked by mcpserver.Approved). A second line of defence behind the
// mcpserver handler: whatever reaches CallTool without it is refused.
var (
	errMCPNotApproved = errors.New("this Memo tool runs only with the user's approval for the call")
	errMCPNoCalendar  = errors.New("Memo's calendar is not open; restarting Memo may help")
)

func (b mcpBackend) CallTool(ctx context.Context, sessionID, name string, args json.RawMessage) (string, error) {
	ex := b.a.agentExecutor
	if ex == nil {
		return "", errors.New("Memo's agent is not ready yet")
	}
	def, ok := ex.Registry().Get(name)
	if !ok {
		return "", fmt.Errorf("unknown tool: %s", name)
	}
	approved := mcpserver.Approved(ctx)
	if def.Danger(args) != agent.Safe && !approved {
		return "", errMCPNotApproved
	}
	b.a.noteFeature("mcp_server")
	// The same service a chat turn carries (routeStreamInner): calendar
	// availability and the twin's dev/project tools read through it.
	ctx = tools.WithCommunicationService(ctx, b.a)
	// Its web access does not reach Memo itself, where it would read what the
	// client was not given.
	ctx = tools.WithoutMemo(ctx, b.a.WebServerPort())
	var onEvent func(agent.AgentEvent)
	if approved {
		// The user already approved this exact call. If the executor still
		// asks (no stored policy), answer with that approval — once, never
		// "always": a later call asks again. A stored "deny forever" is
		// never reached here and still wins.
		onEvent = func(ev agent.AgentEvent) {
			if ev.Type == agent.EventPermissionRequest {
				go func() { _ = ex.HandlePermissionResponse(ev.RequestID, agent.AllowOnce) }()
			}
		}
	}
	return ex.ExecuteToolCall(ctx, sessionID, name, args, onEvent)
}

// ── approvals asked in Memo (mcpserver.ApprovalBackend) ──────────────────

// MCPApproval is one MCP call waiting for the user's answer in Memo.
type MCPApproval struct {
	ID     string `json:"id"`
	Client string `json:"client"`
	Tool   string `json:"tool"`
	// Message is the whole question as text in the UI language; Fields are
	// its parts, for a window that labels them itself.
	Message   string                    `json:"message"`
	Fields    []mcpserver.ApprovalField `json:"fields"`
	CreatedAt time.Time                 `json:"created_at"`
	// ExpiresIn is how many seconds the call still waits. Seconds and not a
	// time: the phone's clock may differ from this machine's.
	ExpiresIn int `json:"expires_in"`

	deadline time.Time
	answer   chan bool
}

// view is what leaves the backend, with the time left as of now.
func (ap *MCPApproval) view() MCPApproval {
	v := *ap
	v.answer = nil
	v.ExpiresIn = max(0, int(time.Until(ap.deadline).Round(time.Second).Seconds()))
	return v
}

// mcpEndedApproval remembers why an approval is no longer waiting, so a late
// answer can be told so.
type mcpEndedApproval struct {
	id  string
	why error
}

// RequestApproval queues the call, tells the UI ("mcp:approval_request"),
// and waits for ResolveMCPApproval or ctx's deadline.
func (b mcpBackend) RequestApproval(ctx context.Context, c mcpserver.Client, r mcpserver.ApprovalRequest) (mcpserver.ApprovalAnswer, error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return mcpserver.ApprovalRefused, errors.New("an approval needs a deadline")
	}
	ap := &MCPApproval{
		ID:        remoteauth.GenerateDeviceID(),
		Client:    c.Name,
		Tool:      r.Tool,
		Message:   r.Message,
		Fields:    r.Fields,
		CreatedAt: time.Now(),
		deadline:  deadline,
		answer:    make(chan bool, 1),
	}
	b.a.mcpApprovalsMu.Lock()
	if b.a.mcpApprovals == nil {
		b.a.mcpApprovals = map[string]*MCPApproval{}
	}
	b.a.mcpApprovals[ap.ID] = ap
	b.a.mcpApprovalsMu.Unlock()

	// Without the text: events are logged, and a mail does not belong there.
	if ev, err := json.Marshal(map[string]string{"id": ap.ID, "client": ap.Client, "tool": ap.Tool}); err == nil {
		b.a.emitEvent("mcp:approval_request", string(ev))
	}
	answered := func(yes bool) (mcpserver.ApprovalAnswer, error) {
		if yes {
			return mcpserver.ApprovalGranted, nil
		}
		return mcpserver.ApprovalRefused, nil
	}
	select {
	case yes := <-ap.answer:
		return answered(yes)
	case <-ctx.Done():
		// Whoever takes the call off the list decides how it ended: a person
		// told "approved" must not meet a call that has just expired.
		if _, err := b.a.endMCPApproval(ap.ID, mcpserver.ErrApprovalExpired); err != nil {
			return answered(<-ap.answer)
		}
		return mcpserver.ApprovalExpired, nil
	}
}

// endMCPApproval takes a waiting call off the list. If it is not waiting any
// more, the error says why.
func (a *App) endMCPApproval(id string, why error) (*MCPApproval, error) {
	a.mcpApprovalsMu.Lock()
	defer a.mcpApprovalsMu.Unlock()
	ap, ok := a.mcpApprovals[id]
	if !ok {
		for _, e := range a.mcpApprovalsEnded {
			if e.id == id {
				return nil, e.why
			}
		}
		// Unknown after a restart: the agent that asked is gone too.
		return nil, mcpserver.ErrApprovalExpired
	}
	delete(a.mcpApprovals, id)
	a.mcpApprovalsEnded = append(a.mcpApprovalsEnded, mcpEndedApproval{id, why})
	if extra := len(a.mcpApprovalsEnded) - 50; extra > 0 {
		a.mcpApprovalsEnded = slices.Delete(a.mcpApprovalsEnded, 0, extra)
	}
	return ap, nil
}

// ListMCPApprovals returns the calls waiting for an answer, oldest first.
func (a *App) ListMCPApprovals() []MCPApproval {
	a.mcpApprovalsMu.Lock()
	defer a.mcpApprovalsMu.Unlock()
	out := make([]MCPApproval, 0, len(a.mcpApprovals))
	for _, ap := range a.mcpApprovals {
		out = append(out, ap.view())
	}
	slices.SortFunc(out, func(x, y MCPApproval) int { return x.CreatedAt.Compare(y.CreatedAt) })
	return out
}

// MCPApprovalsJSON is ListMCPApprovals for the webserver, which cannot
// import this package.
func (a *App) MCPApprovalsJSON() any { return a.ListMCPApprovals() }

// ResolveMCPApproval answers a waiting call. The error is
// mcpserver.ErrApprovalExpired or ErrApprovalAnswered when it no longer
// waits: the answer had no effect, and the user has to be told.
func (a *App) ResolveMCPApproval(id string, approve bool) error {
	ap, err := a.endMCPApproval(id, mcpserver.ErrApprovalAnswered)
	if err != nil {
		return err
	}
	ap.answer <- approve // buffered, and only the one who ended it sends
	return nil
}

func (b mcpBackend) MailAccount(id string) string {
	for _, acct := range b.a.MailListAccounts() {
		if acct.ID == id {
			return acct.Email
		}
	}
	return ""
}

func (b mcpBackend) ResolveChat(chat string) (string, string, error) {
	return tools.FindWhatsAppChat(chat)
}

func (b mcpBackend) Localize(tr, en string) string { return b.a.t(tr, en) }

// SkillPrompts offers the user's installed Memo skills as MCP prompts.
func (b mcpBackend) SkillPrompts() []mcpserver.SkillPrompt {
	defs := b.a.ListSkills()
	out := make([]mcpserver.SkillPrompt, 0, len(defs))
	for _, d := range defs {
		instr := d.Instructions
		if instr == "" {
			instr = d.Manifest.Instructions
		}
		out = append(out, mcpserver.SkillPrompt{Name: d.Manifest.Name, Description: d.Manifest.Description, Instructions: instr})
	}
	return out
}

func (b mcpBackend) Version() string { return b.a.GetVersion() }

// GetMCPStatus returns the MCP server's switch, its clients (token hashes
// never leave the backend: MCPClient.TokenHash is json:"-") and the tool
// groups a client can be given.
func (a *App) GetMCPStatus() (enabled bool, clients []config.MCPClient, groups []string) {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	clients = slices.Clone(a.cfg.MCP.Clients)
	if clients == nil {
		clients = []config.MCPClient{}
	}
	for i := range clients {
		// Older clients are stored with "none" or nothing, which has meant
		// the general memory since December 2026. Say what they really get.
		if s := clients[i].MemoryScope; s == "" || s == mcpserver.MemoryScopeNone {
			clients[i].MemoryScope = mcpserver.MemoryScopeGeneral
		}
		clients[i].LastUsedAt = a.mcpUsed.last(clients[i].ID)
	}
	return a.cfg.MCP.Enabled, clients, mcpGroups()
}

// mcpGroups are the groups that mean something on this computer.
func mcpGroups() []string {
	groups := mcpserver.KnownGroups()
	if !agent.OSMode() {
		groups = slices.DeleteFunc(groups, func(g string) bool { return g == mcpserver.GroupSystem })
	}
	return groups
}

// SetMCPEnabled turns the MCP server on or off and persists the choice.
//
// config.Save runs under cfgMu in all three writers here: Save normalizes
// the very *AppConfig it is given (validate writes defaults into it), so
// saving a.cfg after unlocking races every concurrent reader of a.cfg —
// caught by -race against the embedding startup goroutine.
func (a *App) SetMCPEnabled(enabled bool) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.cfg.MCP.Enabled = enabled
	return config.Save(a.cfg)
}

// checkMCPMemoryScope accepts the scopes a client can be given now. "none" is
// refused although stored clients may carry it: it no longer keeps anybody
// away from the memory, and whoever asks for it wants exactly that.
func checkMCPMemoryScope(scope string) error {
	if scope == mcpserver.MemoryScopeNone {
		return errors.New("memory scope \"none\" does not exist any more; to keep the agent away from your memory, leave out the memory group")
	}
	if !mcpserver.ValidMemoryScope(scope) {
		return fmt.Errorf("unknown memory scope %q (general or all)", scope)
	}
	return nil
}

func checkMCPGroups(groups []string) error {
	if len(groups) == 0 {
		return errors.New("a client needs at least one tool group")
	}
	for _, g := range groups {
		if !mcpserver.KnownGroup(g) {
			return fmt.Errorf("unknown tool group %q", g)
		}
	}
	return nil
}

// CreateMCPClient registers a new MCP client and returns its token. The
// token is shown this once; only its hash is persisted. nil groups mean
// mcpserver.DefaultGroups, an empty list is an error: somebody who ticked
// nothing must not get the defaults. An empty memoryScope means
// mcpserver.MemoryScopeGeneral.
func (a *App) CreateMCPClient(name string, groups []string, memoryScope string) (config.MCPClient, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return config.MCPClient{}, "", errors.New("client name is required")
	}
	if err := checkMCPMemoryScope(memoryScope); err != nil {
		return config.MCPClient{}, "", err
	}
	if memoryScope == "" {
		memoryScope = mcpserver.MemoryScopeGeneral
	}
	if groups == nil {
		groups = slices.Clone(mcpserver.DefaultGroups)
	}
	if err := checkMCPGroups(groups); err != nil {
		return config.MCPClient{}, "", err
	}
	token := "memo-mcp-" + strings.TrimPrefix(remoteauth.GenerateDeviceToken(), "memo-")
	client := config.MCPClient{
		ID:          remoteauth.GenerateDeviceID(),
		Name:        name,
		TokenHash:   remoteauth.HashToken(token),
		Groups:      slices.Compact(slices.Sorted(slices.Values(groups))),
		MemoryScope: memoryScope,
		CreatedAt:   time.Now().UTC().Truncate(time.Second),
	}
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.cfg.MCP.Clients = append(a.cfg.MCP.Clients, client)
	if err := config.Save(a.cfg); err != nil {
		a.cfg.MCP.Clients = a.cfg.MCP.Clients[:len(a.cfg.MCP.Clients)-1]
		return config.MCPClient{}, "", err
	}
	return client, token, nil
}

// UpdateMCPClient changes what an existing client may use, keeping its id
// and token, so granting e.g. memory_write does not mean re-installing the
// agent. A nil groups keeps the current groups; an empty memoryScope keeps
// the current scope. What is taken away stops working at once, also for a
// connected agent (every call looks its rights up, see ClientByID); a new
// tool shows up when the agent opens its next MCP session.
func (a *App) UpdateMCPClient(id string, groups []string, memoryScope string) (config.MCPClient, error) {
	if err := checkMCPMemoryScope(memoryScope); err != nil {
		return config.MCPClient{}, err
	}
	if groups != nil {
		if err := checkMCPGroups(groups); err != nil {
			return config.MCPClient{}, err
		}
	}
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	i := slices.IndexFunc(a.cfg.MCP.Clients, func(c config.MCPClient) bool { return c.ID == id })
	if i < 0 {
		return config.MCPClient{}, fmt.Errorf("no MCP client with id %q", id)
	}
	old := a.cfg.MCP.Clients[i]
	updated := old
	if groups != nil {
		updated.Groups = slices.Compact(slices.Sorted(slices.Values(groups)))
	}
	if memoryScope != "" {
		updated.MemoryScope = memoryScope
	}
	a.cfg.MCP.Clients[i] = updated
	if err := config.Save(a.cfg); err != nil {
		a.cfg.MCP.Clients[i] = old
		return config.MCPClient{}, err
	}
	return updated, nil
}

// DeleteMCPClient revokes a client; its token stops working immediately.
func (a *App) DeleteMCPClient(id string) error {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	before := len(a.cfg.MCP.Clients)
	a.cfg.MCP.Clients = slices.DeleteFunc(a.cfg.MCP.Clients, func(c config.MCPClient) bool { return c.ID == id })
	if len(a.cfg.MCP.Clients) == before {
		return fmt.Errorf("no MCP client with id %q", id)
	}
	return config.Save(a.cfg)
}

// ── memory (mcpserver.MemoryBackend) ─────────────────────────────────────

func (b mcpBackend) MemoryEnabled() bool { return b.a.GetMemoryEnabled() }

// ProjectForPaths finds the Memo project containing one of the agent's
// workspace roots. Only folders already set up with `.memo/` count:
// project.Manager.Open on a plain folder would hand out a pending id and
// write it to projects.json, and an agent works in many folders that were
// never meant to become Memo projects.
func (b mcpBackend) ProjectForPaths(paths []string) (id, root string, ok bool) {
	pm := b.a.projectManager()
	for _, p := range paths {
		r, found := pm.Guard().FindRoot(p)
		if !found {
			continue
		}
		res, err := pm.Open(r)
		if err != nil || !res.SetUp || res.ID == "" {
			continue
		}
		return res.ID, res.Root, true
	}
	return "", "", false
}

// mcpMemoryScope maps an MCP access to the store's scope. General access is
// the general pool alone (ProjectScope("")), never memory.AllProjects: an
// outside agent must not read other projects' memory either.
func mcpMemoryScope(acc mcpserver.MemoryAccess) (memory.Scope, error) {
	switch {
	case acc.ProjectID != "":
		return memory.ProjectScope(acc.ProjectID), nil
	case acc.General, acc.All:
		// All reads every pool (mcpMemoryPools), but a save outside a
		// project goes to the general pool, like a plain Memo chat.
		return memory.ProjectScope(""), nil
	}
	return memory.Scope{}, errors.New("no memory access")
}

func toMCPItems(rs []memory.MemoryResult, limit int) []mcpserver.MemoryItem {
	out := make([]mcpserver.MemoryItem, 0, min(len(rs), limit))
	for _, r := range rs {
		if len(out) == limit {
			break
		}
		it := mcpserver.MemoryItem{Content: r.Content, Date: r.Timestamp, Tags: r.Tags, Kind: mcpMemoryKind(r), Match: mcpMemoryMatch(r)}
		if r.Source == "explicit" && r.Importance == 5 {
			it.ID = mcpserver.MemoryID(r.ID) // pinned: what ListPinned lists
		}
		out = append(out, it)
	}
	return out
}

func (b mcpBackend) SearchMemory(ctx context.Context, acc mcpserver.MemoryAccess, query string, limit int) ([]mcpserver.MemoryItem, error) {
	search := &mcpSearch{a: b.a, query: query, limit: limit}
	if acc.All {
		return b.searchPools(acc, limit, func(sc memory.Scope) ([]memory.MemoryResult, error) {
			return search.in(ctx, sc)
		})
	}
	sc, err := mcpMemoryScope(acc)
	if err != nil {
		return nil, err
	}
	rs, err := search.in(ctx, sc)
	if err != nil {
		return nil, err
	}
	return toMCPItems(rs, limit), nil
}

func (b mcpBackend) KnownFacts(ctx context.Context, acc mcpserver.MemoryAccess, limit int) ([]mcpserver.MemoryItem, error) {
	if acc.All {
		return b.searchPools(acc, limit, func(sc memory.Scope) ([]memory.MemoryResult, error) {
			return b.pinnedFacts(ctx, sc)
		})
	}
	sc, err := mcpMemoryScope(acc)
	if err != nil {
		return nil, err
	}
	facts, err := b.pinnedFacts(ctx, sc)
	if err != nil {
		return nil, err
	}
	return toMCPItems(facts, limit), nil
}

func (b mcpBackend) pinnedFacts(ctx context.Context, sc memory.Scope) ([]memory.MemoryResult, error) {
	b.a.storeMu.RLock()
	defer b.a.storeMu.RUnlock()
	if b.a.store == nil {
		return nil, errMCPMemoryNotReady
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return b.a.store.GetPinnedFacts(ctx, sc)
}

// ── media and ask_memo (mcpserver.MediaBackend) ──────────────────────────

// mcpOutputPath is where MCP-made files go: plain files in Memo's data dir
// (not the sealed picture store — the point is that the agent can use them).
func mcpOutputPath(ext string) (string, error) {
	dir := config.DataPath("mcp-output")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(filepath.Join(dir, time.Now().Format("20060102-150405")+"-"+remoteauth.GenerateDeviceID()[:6]+ext))
	if err != nil {
		return "", err
	}
	return abs, nil
}

func extForMIME(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "audio/mpeg":
		return ".mp3"
	case "audio/ogg":
		return ".ogg"
	case "audio/wave", "audio/wav", "audio/x-wav":
		return ".wav"
	}
	if strings.HasPrefix(mime, "image/") {
		return ".png"
	}
	return ".bin"
}

func (b mcpBackend) GenerateImage(ctx context.Context, prompt string) ([]byte, string, string, error) {
	target, ok := b.a.resolveImageTarget(ctx)
	if !ok {
		return nil, "", "", errors.New("no image model configured in Memo (Settings › Images, or an image-capable subscription)")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp, err := target.Gen.GenerateImage(ctx, provider.ImageRequest{Model: target.Model, Prompt: prompt, N: 1})
	if err != nil {
		return nil, "", "", err
	}
	if resp == nil || len(resp.Images) == 0 || resp.Images[0].B64JSON == "" {
		return nil, "", "", errors.New("the image model returned no image")
	}
	data, err := base64.StdEncoding.DecodeString(resp.Images[0].B64JSON)
	if err != nil {
		return nil, "", "", fmt.Errorf("decoding image: %w", err)
	}
	mime := resp.Images[0].MediaType
	if mime == "" {
		mime = http.DetectContentType(data)
	}
	path, err := mcpOutputPath(extForMIME(mime))
	if err != nil {
		return nil, "", "", err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, "", "", err
	}
	b.a.noteFeature("image_gen")
	return data, mime, path, nil
}

func (b mcpBackend) Transcribe(_ context.Context, audio []byte) (string, error) {
	return b.a.TranscribeAudio(audio)
}

func (b mcpBackend) Speak(_ context.Context, text string) (string, string, error) {
	audio, err := b.a.SynthesizeSpeech(text)
	if err != nil {
		return "", "", err
	}
	mime := http.DetectContentType(audio)
	path, err := mcpOutputPath(extForMIME(mime))
	if err != nil {
		return "", "", err
	}
	if err := os.WriteFile(path, audio, 0o600); err != nil {
		return "", "", err
	}
	return mime, path, nil
}

// askableModel keeps web chat providers out of ask_memo: they drive the
// user's real ChatGPT/claude.ai browser window and must never be called in
// the background.
func askableModel(spec string) bool {
	return !strings.HasPrefix(strings.ToLower(spec), "web-")
}

func (b mcpBackend) AskModels() []string {
	var out []string
	for _, m := range b.a.ListGatewayModels() {
		if askableModel(m.ID) {
			out = append(out, m.ID)
		}
	}
	return out
}

// Ask resolves the provider like the Dev Gateway but deliberately not
// through DevGatewayChat: that path adds the general memory when the
// gateway's use_memory switch is on, which would leak it to a client
// confined to a project's memory.
func (b mcpBackend) Ask(ctx context.Context, model, question string) (string, error) {
	if !askableModel(model) {
		return "", errors.New("web chat providers cannot be used from MCP")
	}
	typ, modelID, err := splitGatewayModelSpec(model)
	if err != nil {
		return "", err
	}
	prov, _, _, err := b.a.resolveGatewayProvider(typ, modelID)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	resp, err := prov.ChatCompletion(ctx, provider.ChatRequest{
		Model:    modelID,
		Messages: []provider.Message{{Role: "user", Content: question}},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(resp.Content), nil
}
