package app

import (
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"

	"memo/internal/logx"
	"memo/internal/orchestra"
	"memo/internal/provider"
	"memo/internal/taskloop"
	"memo/internal/truncate"
)

// roleModels holds the resolved model for each planner/executor role. An empty
// field means "unresolved — the caller falls back to its own default (the
// active provider's model)".
type roleModels struct {
	Planner  string
	Coder    string
	Verifier string
}

// roleDirectiveRe matches the single machine-written line persistRoleChoiceToRules
// keeps in AGENTS.md:
//
//	<!-- memo:taskloop planlayıcı=claude kodlayıcı=local doğrulayıcı=local -->
var roleDirectiveRe = regexp.MustCompile(`(?i)<!--\s*memo:taskloop\s+(.+?)\s*-->`)

func (rm roleModels) of(role string) string {
	switch role {
	case "planner":
		return rm.Planner
	case "coder":
		return rm.Coder
	case "verifier":
		return rm.Verifier
	}
	return ""
}

// roleChoiceFor finds what is named for a role ("planner" | "coder" |
// "verifier") of a list. In a list without a plan the coder does the items and
// the verifier reviews them. The first of these counts: the role in Task.md, the
// provider of the whole list there, the role in AGENTS.md, and for a list with a
// plan the role in Settings (File is empty then). No name: the provider in use.
func (a *App) roleChoiceFor(listID, role string) taskloop.NamedProvider {
	if a.taskloopStore != nil {
		if tl, err := a.taskloopStore.Get(listID); err == nil {
			named := tl.Providers
			if named == nil {
				named, _ = a.readNamedProviders(tl) // not started yet, or by an older version
			}
			if c := named[role]; c.Name != "" {
				return c
			}
			if tl.Mode != taskloop.ModePlanner {
				return taskloop.NamedProvider{}
			}
		}
	}
	a.cfgMu.RLock()
	tlc := a.cfg.TaskLoop
	a.cfgMu.RUnlock()
	set := roleModels{Planner: tlc.PlannerModel, Coder: tlc.CoderModel, Verifier: tlc.VerifierModel}
	return taskloop.NamedProvider{Name: strings.TrimSpace(set.of(role))}
}

// readNamedProviders reads what Task.md and the project's rules name for the
// roles of a list. ok is false when the Task.md it came from cannot be read.
func (a *App) readNamedProviders(tl *taskloop.TaskList) (named map[string]taskloop.NamedProvider, ok bool) {
	var file, rules roleModels
	list := ""
	if tl.TaskMdPath != "" {
		parsed, err := taskloop.ParseTaskMd(tl.TaskMdPath)
		if err != nil {
			return nil, false
		}
		file = roleModels{
			Planner:  firstNonEmpty(parsed.Headers["planlayıcı"], parsed.Headers["planlayici"]),
			Coder:    firstNonEmpty(parsed.Headers["kodlayıcı"], parsed.Headers["kodlayici"]),
			Verifier: firstNonEmpty(parsed.Headers["doğrulayıcı"], parsed.Headers["dogrulayici"]),
		}
		list = a.providerPolicyOf(parsed.Headers).pinned
	}
	if sm := a.getSessionManager(); sm != nil {
		if text, err := taskloop.ReadRules(sm.GetProjectPath(tl.ChatID)); err == nil {
			rules = parseRoleDirectives(text)
		}
	}
	named = map[string]taskloop.NamedProvider{}
	for _, role := range []string{"planner", "coder", "verifier"} {
		switch {
		case file.of(role) != "":
			named[role] = taskloop.NamedProvider{Name: file.of(role), File: "Task.md", List: list}
		case list != "":
			named[role] = taskloop.NamedProvider{Name: list, File: "Task.md"}
		case rules.of(role) != "":
			named[role] = taskloop.NamedProvider{Name: rules.of(role), File: "AGENTS.md"}
		}
	}
	return named, true
}

// noteNamedProviders keeps what the files of a list name now for the run that
// starts. When its Task.md cannot be read, what was read before still counts.
func (a *App) noteNamedProviders(tl *taskloop.TaskList) {
	named, ok := a.readNamedProviders(tl)
	if !ok {
		return
	}
	if err := a.taskloopStore.SetProviders(tl.ID, named); err != nil {
		logx.Printf("taskloop: keep the providers of %s: %v", tl.ID, err)
	}
}

// checkNamedProviders looks up whoever is named for the roles of a list before it
// starts: a name that cannot be used stops it there. A local model that does not
// run is no reason yet, it may be started in the meantime.
func (a *App) checkNamedProviders(listID, mode string) error {
	roles := []string{"coder", "verifier"}
	if mode == taskloop.ModePlanner {
		roles = append([]string{"planner"}, roles...)
	}
	for _, role := range roles {
		c := a.roleChoiceFor(listID, role)
		if isLocalChoice(c.Name) {
			continue
		}
		if rp := a.resolveOneRoleProvider(c); rp.err != nil {
			return rp.err
		}
	}
	return nil
}

// roleProvider is where one role of a list runs. All of it is empty when nothing
// was named for the role.
type roleProvider struct {
	router *provider.Router // holds the named provider and nothing to fall back to
	name   string
	model  string
	effort string
	err    error // the named one cannot be used: a *taskloop.ProviderUnusableError
}

// resolveOneRoleProvider finds the provider c names. One that cannot be used is
// an error: the text of the list must not go to another one instead.
func (a *App) resolveOneRoleProvider(c taskloop.NamedProvider) roleProvider {
	if c.Name == "" {
		return roleProvider{}
	}
	if isLocalChoice(c.Name) {
		r, m, e, err := a.localLlamaAgentRouter()
		if err != nil {
			return roleProvider{name: orchestra.LocalModel, err: &taskloop.ProviderUnusableError{Text: err.Error()}}
		}
		return roleProvider{router: r, name: orchestra.LocalModel, model: m, effort: e}
	}
	p, err := a.namedTaskProvider(c)
	if err != nil {
		return roleProvider{name: c.Name, err: err}
	}
	if err := provider.Allowed(p, ""); err != nil { // "Only on this computer" is on
		return roleProvider{name: c.Name, err: &taskloop.ProviderUnusableError{Text: a.FriendlyError(err.Error())}}
	}
	router := provider.NewRouter([]provider.ProviderConfig{p})
	if !router.HasActiveProvider() {
		return roleProvider{name: c.Name, err: a.unusableChoice(c, choiceIncomplete, p.Name)}
	}
	return roleProvider{router: router, name: p.Name, model: p.Model, effort: p.EffortLevel}
}

// isLocalChoice reports whether a name means the model on this computer: "local",
// also with a model behind it.
func isLocalChoice(name string) bool {
	head, _, _ := strings.Cut(name, "/")
	return orchestra.IsLocal(strings.TrimSpace(head))
}

// namedTaskProvider finds the provider c names, set to the model c names there.
// A name that is not found is never taken for a model of the provider in use: it
// may be a provider that was renamed or mistyped.
func (a *App) namedTaskProvider(c taskloop.NamedProvider) (provider.ProviderConfig, error) {
	a.providerMu.RLock()
	cfgMgr, active := a.providerCfgMgr, a.activeProviderName
	a.providerMu.RUnlock()
	var on, off []provider.ProviderConfig
	if cfgMgr != nil {
		on = cfgMgr.GetEnabled()
		for _, p := range cfgMgr.GetAll() {
			if !p.Enabled {
				off = append(off, p)
			}
		}
	}
	// A model alone is looked for at the provider of the list, then at the one in
	// use, then at the others.
	home, _, hasHome := taskProviderByName(on, c.List)
	rank := func(p provider.ProviderConfig) int {
		switch {
		case hasHome && p.Name == home.Name:
			return 0
		case p.Name == active:
			return 1
		}
		return 2
	}
	sort.SliceStable(on, func(i, j int) bool { return rank(on[i]) < rank(on[j]) })

	find := []taskProviderLookup{taskProviderByName, taskProviderByModel}
	if c.File == "" {
		// Chosen in Settings: the menus there keep the model alone, and its name can
		// look like "provider/model".
		find = []taskProviderLookup{taskProviderByModel, taskProviderByName}
	}
	for _, by := range find {
		if p, model, ok := by(on, c.Name); ok {
			if provider.IsOptInOnly(p.Type) {
				return p, a.unusableChoice(c, choiceWebChat, p.Name)
			}
			return taskProviderWith(p, model), nil
		}
		if p, _, ok := by(off, c.Name); ok {
			return p, a.unusableChoice(c, choiceOff, p.Name)
		}
	}
	if hasHome && !provider.IsOptInOnly(home.Type) {
		return taskProviderWith(home, c.Name), nil // a model it was not asked for yet
	}
	return provider.ProviderConfig{}, a.unusableChoice(c, choiceUnknown, "")
}

type taskProviderLookup func(list []provider.ProviderConfig, name string) (p provider.ProviderConfig, model string, ok bool)

// taskProviderByName finds "provider" or "provider/model" by the provider's own
// name, then by its type. model is "" when none was given.
func taskProviderByName(list []provider.ProviderConfig, name string) (provider.ProviderConfig, string, bool) {
	head, model, _ := strings.Cut(name, "/")
	head, model = strings.TrimSpace(head), strings.TrimSpace(model)
	for _, want := range []struct{ name, model string }{{name, ""}, {head, model}} {
		if want.name == "" {
			continue
		}
		for _, same := range []func(provider.ProviderConfig) bool{
			func(p provider.ProviderConfig) bool { return p.Name == want.name },
			func(p provider.ProviderConfig) bool { return strings.EqualFold(p.Name, want.name) },
			func(p provider.ProviderConfig) bool { return strings.EqualFold(string(p.Type), want.name) },
		} {
			for _, p := range list {
				if same(p) {
					return p, want.model, true
				}
			}
		}
	}
	return provider.ProviderConfig{}, "", false
}

// taskProviderByModel finds the provider a model is set up at.
func taskProviderByModel(list []provider.ProviderConfig, model string) (provider.ProviderConfig, string, bool) {
	for _, p := range list {
		if p.ModelKind(model) != "" {
			return p, model, true
		}
	}
	return provider.ProviderConfig{}, "", false
}

// taskProviderWith is p set to model; "" keeps its own.
func taskProviderWith(p provider.ProviderConfig, model string) provider.ProviderConfig {
	if model != "" && model != p.Model {
		p.Model, p.ContextTokens = model, 0 // the saved window belongs to the provider's own model
		if p.Name == subsProviderName {
			p.EffortLevel = supportedSubscriptionEffort(model, p.EffortLevel)
		}
	}
	p.Models = nil // a model that is not in the provider's list works too
	return p
}

type choiceProblem int

const (
	choiceUnknown choiceProblem = iota
	choiceOff
	choiceIncomplete // no address or no model
	choiceWebChat
)

// unusableChoice says which name cannot be used, where it is written and what to
// do. owner is the provider that was found for it.
func (a *App) unusableChoice(c taskloop.NamedProvider, problem choiceProblem, owner string) error {
	where := c.File + a.t(` dosyasında "%s" yazıyor`, ` names "%s"`)
	other := a.t("dosyaya başka bir ad yaz", "name another one in the file")
	if c.File == "" {
		where = a.t(`Ayarlar › Görev Döngüsü'nde "%s" seçili`, `"%s" is chosen under Settings › Task Loop`)
		other = a.t("başka bir model seç", "choose another model there")
	}
	it := a.t("bu sağlayıcı", "this provider")
	if head, _, _ := strings.Cut(c.Name, "/"); !strings.EqualFold(c.Name, owner) && !strings.EqualFold(strings.TrimSpace(head), owner) {
		it = fmt.Sprintf(a.t(`sağlayıcısı "%s"`, `its provider "%s"`), owner)
	}
	var why string
	switch problem {
	case choiceOff:
		why = fmt.Sprintf(a.t(
			" ama %s kapalı. Ayarlar › API Sağlayıcıları'ndan aç ya da %s.",
			", but %s is switched off. Switch it on under Settings › API Providers or %s."), it, other)
	case choiceIncomplete:
		why = fmt.Sprintf(a.t(
			" ama %s eksik ayarlanmış. Ayarlar › API Sağlayıcıları'ndan tamamla ya da %s.",
			", but %s is not set up completely. Complete it under Settings › API Providers or %s."), it, other)
	case choiceWebChat:
		why = fmt.Sprintf(a.t(
			" ama bir web sohbeti görev listesinde çalışamaz. Bunun yerine %s.",
			", but a web chat cannot work on a task list. Instead, %s."), other)
	default:
		why = fmt.Sprintf(a.t(
			" ama Memo'da bu adda bir sağlayıcı ya da model yok. Adı kontrol et (model: sağlayıcı/model), Ayarlar › API Sağlayıcıları'ndan ekle ya da %s.",
			", but Memo has no provider or model with that name. Check it (a model is written provider/model), add it under Settings › API Providers or %s."), other)
	}
	return &taskloop.ProviderUnusableError{Text: fmt.Sprintf(where, truncate.Text(c.Name, 80)) + why +
		a.t(" Hiçbir şey başka bir yere gönderilmedi.", " Nothing was sent anywhere else.")}
}

// planexecRoleRouter returns a role's own private router, or nil when nothing is
// named for it (so the caller falls back to its global default, including the
// local-model path). Used where only the router matters.
func (a *App) planexecRoleRouter(listID, role string) (*provider.Router, error) {
	rp := a.resolveOneRoleProvider(a.roleChoiceFor(listID, role))
	return rp.router, rp.err
}

// listTextRouter is where text about a whole list goes, its closing report and its
// shortened state: to who checks the work, else to who does it. nil when neither is
// named: the model of the chat.
func (a *App) listTextRouter(listID string) (*provider.Router, error) {
	router, err := a.planexecRoleRouter(listID, "verifier")
	if router == nil && err == nil {
		router, err = a.planexecRoleRouter(listID, "coder")
	}
	return router, err
}

// planexecRouting resolves the router/model/effort a planexec role should run
// against for a given list: the role's own provider when one is named for it
// (planner on Claude, coder on local, …), otherwise the global agent provider.
// This is what makes two lists able to run planner/coder/verifier on entirely
// different providers at the same time (v4.6.0 Faz B). role is
// "planner" | "coder" | "verifier".
func (a *App) planexecRouting(listID, role string) (*provider.Router, string, string, error) {
	rp := a.resolveOneRoleProvider(a.roleChoiceFor(listID, role))
	if rp.router != nil || rp.err != nil {
		return rp.router, rp.model, rp.effort, rp.err
	}
	return a.resolveAgentProvider()
}

// providerPolicy is a list's cross-provider fallback stance. Default (zero
// value) = locked: the task runs only on the provider it started with; a dead
// provider parks + notifies instead of roaming data/providers.json.
type providerPolicy struct {
	roaming bool   // "# sağlayıcı: otomatik" (or config ProviderRoaming) — try other enabled providers on failure
	pinned  string // "# sağlayıcı: <name>" — snapshot this specific enabled provider instead of the global active one
}

// resolveProviderPolicy reads a list's "# sağlayıcı:" Task.md header, falling
// back to the global config default. Values: "sabit"/"" (locked, default),
// "otomatik" (roaming), or a provider name/type (pinned, still no roaming).
func (a *App) resolveProviderPolicy(listID string) providerPolicy {
	var headers map[string]string
	if a.taskloopStore != nil {
		if tl, err := a.taskloopStore.Get(listID); err == nil && tl.TaskMdPath != "" {
			if parsed, perr := taskloop.ParseTaskMd(tl.TaskMdPath); perr == nil {
				headers = parsed.Headers
			}
		}
	}
	return a.providerPolicyOf(headers)
}

func (a *App) providerPolicyOf(headers map[string]string) providerPolicy {
	raw := firstNonEmpty(headers["sağlayıcı"], headers["saglayici"],
		headers["sağlayici"], headers["saglayıcı"], headers["provider"])
	switch strings.ToLower(raw) {
	case "otomatik", "auto", "automatic", "roam", "fallback":
		return providerPolicy{roaming: true}
	case "":
		a.cfgMu.RLock()
		roam := a.cfg.TaskLoop.ProviderRoaming
		a.cfgMu.RUnlock()
		return providerPolicy{roaming: roam}
	case "sabit", "kilitli", "locked", "fixed", "pinned":
		return providerPolicy{}
	default:
		return providerPolicy{pinned: raw}
	}
}

// parseRoleDirectives reads the "<!-- memo:taskloop k=v … -->" line out of a
// rules blob. Unknown keys are ignored.
func parseRoleDirectives(rulesText string) roleModels {
	var rm roleModels
	m := roleDirectiveRe.FindStringSubmatch(rulesText)
	if m == nil {
		return rm
	}
	for _, tok := range strings.Fields(m[1]) {
		k, v, ok := strings.Cut(tok, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "planlayıcı", "planlayici", "planner":
			rm.Planner = strings.TrimSpace(v)
		case "kodlayıcı", "kodlayici", "coder":
			rm.Coder = strings.TrimSpace(v)
		case "doğrulayıcı", "dogrulayici", "verifier":
			rm.Verifier = strings.TrimSpace(v)
		}
	}
	return rm
}

// persistRoleChoiceToRules writes/updates the machine directive line in the
// project's AGENTS.md (creating it if missing) so a resolved role choice is
// not asked again. role is "planlayıcı" | "kodlayıcı" | "doğrulayıcı".
func (a *App) persistRoleChoiceToRules(projectRoot, role, model string) error {
	if projectRoot == "" || strings.TrimSpace(model) == "" {
		return nil
	}
	path := projectRoot + string(os.PathSeparator) + "AGENTS.md"
	existing, _ := os.ReadFile(path)
	text := string(existing)

	current := parseRoleDirectives(text)
	switch role {
	case "planlayıcı":
		current.Planner = model
	case "kodlayıcı":
		current.Coder = model
	case "doğrulayıcı":
		current.Verifier = model
	default:
		return nil
	}

	var parts []string
	if current.Planner != "" {
		parts = append(parts, "planlayıcı="+current.Planner)
	}
	if current.Coder != "" {
		parts = append(parts, "kodlayıcı="+current.Coder)
	}
	if current.Verifier != "" {
		parts = append(parts, "doğrulayıcı="+current.Verifier)
	}
	line := "<!-- memo:taskloop " + strings.Join(parts, " ") + " -->"

	if roleDirectiveRe.MatchString(text) {
		text = roleDirectiveRe.ReplaceAllString(text, line)
	} else {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += line + "\n"
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
