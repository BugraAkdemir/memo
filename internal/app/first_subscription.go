// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"cmp"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	"memo/internal/bysystem"
	"memo/internal/cliproxy"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/logx"
	"memo/internal/provider"
	"memo/internal/signin"
)

// A person who chose a subscription in the setup of the system could not sign in
// there: no browser runs while a system is installed. What they chose waits in a
// file, and the first Memo that starts leads them to the page for it, once.

// pendingSignIn is SetupResult.Pending while nobody has signed in yet.
const pendingSignIn = "sign_in"

type chosenService struct {
	Service string `json:"service"`
	// Shown is set when the page was opened. Closing it puts the sign-in off; from
	// then on it waits in the settings and nothing opens by itself.
	Shown bool `json:"shown"`
}

func chosenServiceFile() string { return filepath.Join(config.ConfigDir(), "sign-in.json") }

func readChosenService() (c chosenService, ok bool) {
	raw, err := os.ReadFile(chosenServiceFile())
	return c, err == nil && json.Unmarshal(raw, &c) == nil && c.Service != ""
}

func (c chosenService) save() error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return fileutil.AtomicWrite(chosenServiceFile(), raw, 0o600)
}

func (s *firstSetup) prepareSubscription(c SetupCatalogue, id string, state *signin.State) error {
	if id == "" {
		return &SetupProblem{"service_missing", "Aboneliğinin hangi hizmette olduğunu seç.", "Choose the service your subscription is with."}
	}
	for _, service := range c.Services {
		if service.ID != id {
			continue
		}
		s.service = &chosenService{Service: id}
		s.res.Provider, s.res.Pending = id, pendingSignIn
		if state != nil {
			// One that cannot be used is no reason to lose the choice: the page
			// comes after the first login then.
			if state.Check(id) == nil && service.DuringInstall {
				s.signedIn, s.res.Pending = state, ""
				s.service.Shown = true
			}
		}
		if service.Agent != "" {
			s.agents = append(s.agents, service.Agent) // the program that the sign-in happens in
		}
		return nil
	}
	return &SetupProblem{"unknown_service", "Bu hizmet listede yok.", "This service is not in the list."}
}

// prepareAgents checks the agents of other makers that the person wants beside Memo.
func (s *firstSetup) prepareAgents(c SetupCatalogue, wanted []string) error {
	for _, id := range wanted {
		if !slices.ContainsFunc(c.Agents, func(a SetupAgent) bool { return a.ID == id }) {
			return &SetupProblem{"unknown_agent", "Bu araç listede yok.", "This agent is not in the list."}
		}
	}
	s.agents = append(s.agents, wanted...)
	return nil
}

// AgentsToFetchPath is the list of agents that are still to be fetched, as the
// person, after the first login (`memo mcp follow`).
func AgentsToFetchPath() string { return filepath.Join(config.ConfigDir(), "agents-to-fetch.json") }

func (s *firstSetup) saveAgents() error {
	if len(s.agents) == 0 {
		return nil
	}
	if err := os.MkdirAll(config.ConfigDir(), 0o700); err != nil {
		return err
	}
	slices.Sort(s.agents)
	raw, err := json.Marshal(slices.Compact(s.agents))
	if err != nil {
		return err
	}
	return fileutil.AtomicWrite(AgentsToFetchPath(), raw, 0o600)
}

// subscriptionStatus fills in a subscription that is used, or that waits for the
// sign-in.
func (r SetupResult) subscription(service string) SetupResult {
	r.Configured, r.Mode, r.Provider = true, "subscription", service
	return r
}

// agentsOnlyFile is there when Memo is wanted only for the agents of others. A model
// that is set up later counts more than the file.
func agentsOnlyFile() string { return filepath.Join(config.ConfigDir(), "agents-only") }

func noteAgentsOnly() error { return fileutil.AtomicWrite(agentsOnlyFile(), nil, 0o600) }

func hasCredential(service string) bool {
	return slices.ContainsFunc(cliproxy.New(config.DataPath("cliproxy")).Accounts(), func(a cliproxy.Account) bool { return a.Provider == service })
}

// serviceOf is the service of the setup's list behind a provider, "" when the
// provider is no subscription.
func serviceOf(p provider.ProviderConfig) string {
	switch {
	case isSubsMarker(p):
		if c, ok := readChosenService(); ok && c.Service != cliproxy.ProviderClaude {
			return c.Service
		}
		return cliproxy.ProviderCodex
	case p.Type == provider.ProviderClaudeCodeCLI:
		return cliproxy.ProviderClaude
	}
	return ""
}

var openSignInPage = func() error { return bysystem.OpenWindow("", "--page", "subscriptions") }

// leadToSignIn opens the sign-in page for a person who chose a subscription and has
// not seen the page yet.
func (a *App) leadToSignIn() {
	if claudeCodeOnly() && a.claudeCode.account(a.lifecycle()).SignedIn {
		if c, ok := readChosenService(); ok && c.Service == cliproxy.ProviderClaude {
			a.useClaudeCode()
		}
	}
	c, ok := readChosenService()
	if !ok || c.Shown || !bysystem.Installed() || a.signedIn(c.Service) {
		return
	}
	// Noted first: a page that opens at every login would be worse than one that
	// never opens, because it can still be found in the settings.
	c.Shown = true
	if err := c.save(); err != nil {
		logx.Printf("subs: %v", err)
		return
	}
	if err := openSignInPage(); err != nil {
		logx.Printf("subs: could not open the sign-in page: %v", err)
	}
}

func (a *App) signedIn(service string) bool {
	if service == cliproxy.ProviderClaude {
		return a.claudeCode.account(a.lifecycle()).SignedIn
	}
	for _, ac := range a.subsManager().Accounts() {
		if cmp.Or(ac.Provider, service) == service {
			return true
		}
	}
	return false
}
