package provider

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/logx"
	"sort"
	"strings"
	"sync"
	"time"
)

// Router manages multiple providers with fallback support.
type Router struct {
	mu         sync.RWMutex
	providers  []*providerEntry
	configs    []ProviderConfig
	activeName string // only this provider (by Name) will be used; empty = use any
}

type providerEntry struct {
	Provider
	cfg       ProviderConfig
	failCount int
	disabled  bool
}

// NewRouter creates a new provider router from configs.
func NewRouter(configs []ProviderConfig) *Router {
	r := &Router{}
	r.UpdateConfigs(configs)
	return r
}

// NewRouterWithProvider wraps a request-scoped provider without registering a
// process-wide constructor or changing any saved configuration.
func NewRouterWithProvider(cfg ProviderConfig, p Provider) *Router {
	return &Router{configs: []ProviderConfig{cfg}, providers: []*providerEntry{{Provider: p, cfg: cfg}}}
}

// UpdateConfigs replaces all provider configs and rebuilds the provider list.
func (r *Router) UpdateConfigs(configs []ProviderConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.configs = configs
	r.providers = nil

	for _, cfg := range configs {
		if !cfg.Enabled {
			continue
		}
		if err := cfg.Validate(); err != nil {
			logx.Printf("PROVIDER: invalid config for %s: %v", cfg.Type, err)
			continue
		}
		p, err := newProvider(cfg) // Allowed is asked before each request
		if err != nil {
			logx.Printf("PROVIDER: failed to create %s: %v", cfg.Type, err)
			continue
		}
		r.providers = append(r.providers, &providerEntry{
			Provider: p,
			cfg:      cfg,
		})
	}

	// Sort by descending priority so higher-priority providers are tried first.
	sort.SliceStable(r.providers, func(i, j int) bool {
		return r.providers[i].cfg.Priority > r.providers[j].cfg.Priority
	})
}

// ActiveProviders returns the list of currently active (enabled) provider configs.
func (r *Router) ActiveProviders() []ProviderConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()

	configs := make([]ProviderConfig, 0, len(r.providers))
	for _, entry := range r.providers {
		if !entry.disabled {
			configs = append(configs, entry.cfg)
		}
	}
	return configs
}

// SelectedConfig returns the first provider this router would actually try,
// respecting the explicit selection, opt-in restrictions and health fallback.
// ActiveProviders lists enabled entries for management and does not apply that
// selection, so it must not be used to identify a delegated request's provider.
func (r *Router) SelectedConfig() (ProviderConfig, bool) {
	entries := r.getActiveEntries()
	if len(entries) == 0 {
		return ProviderConfig{}, false
	}
	return entries[0].cfg, true
}

// AllConfigs returns all provider configs (including disabled).
func (r *Router) AllConfigs() []ProviderConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()

	configs := make([]ProviderConfig, len(r.configs))
	copy(configs, r.configs)
	return configs
}

// ChatCompletion tries providers in order with fallback.
func (r *Router) ChatCompletion(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	entries := r.getActiveEntries()
	if len(entries) == 0 {
		return nil, ErrProviderNotAvailable
	}

	var lastErr error
	for _, entry := range entries {
		if err := Allowed(entry.cfg, req.Model); err != nil {
			lastErr = err
			continue
		}
		resp, err := entry.ChatCompletion(ctx, req)
		if err == nil {
			r.resetFailCount(entry)
			NoteResult(entry.cfg, nil)
			return resp, nil
		}

		lastErr = err

		// Context cancellation/timeout is a user-side or deadline event, not a
		// provider failure. Do not penalise the provider with failCount.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if contextCanceledOrDeadline(err) {
			return nil, err
		}

		r.recordFailure(entry)
		NoteResult(entry.cfg, err)

		var pErr *ProviderError
		if strings.Contains(err.Error(), ErrRateLimited.Error()) {
			pErr = &ProviderError{
				Provider: entry.Name(),
				Err:      fmt.Errorf("%w, falling back to next provider", ErrRateLimited),
			}
		} else {
			pErr = &ProviderError{
				Provider: entry.Name(),
				Err:      fmt.Errorf("%w, falling back to next provider", err),
			}
		}

		logx.Printf("PROVIDER: %v", pErr)
	}

	return nil, fmt.Errorf("all providers failed: %w", lastErr)
}

// ChatCompletionStream tries providers in order with fallback for streaming.
func (r *Router) ChatCompletionStream(ctx context.Context, req ChatRequest) (<-chan StreamChunk, error) {
	entries := r.getActiveEntries()
	if len(entries) == 0 {
		return nil, ErrProviderNotAvailable
	}

	var lastErr error
	for _, entry := range entries {
		if err := Allowed(entry.cfg, req.Model); err != nil {
			lastErr = err
			continue
		}
		ch, err := entry.ChatCompletionStream(ctx, req)
		if err == nil {
			r.resetFailCount(entry)
			NoteResult(entry.cfg, nil)
			return ch, nil
		}

		lastErr = err

		// Do not count context cancellation as a provider failure.
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if contextCanceledOrDeadline(err) {
			return nil, err
		}

		r.recordFailure(entry)
		NoteResult(entry.cfg, err)
		logx.Printf("PROVIDER: %s stream error: %v, falling back", entry.Name(), err)
	}

	return nil, fmt.Errorf("all providers failed: %w", lastErr)
}

// CheckConnection tests each enabled provider and returns their status.
func (r *Router) CheckConnection(ctx context.Context) []ProviderConfig {
	r.mu.RLock()
	entries := r.providers
	r.mu.RUnlock()

	results := make([]ProviderConfig, 0, len(entries))
	for _, entry := range entries {
		cfg := entry.cfg
		// Simple test: list models or basic chat
		err := Allowed(cfg, cfg.Model)
		if err == nil {
			_, err = entry.ListModels(ctx)
		}
		if err != nil {
			cfg.Connected = false
			cfg.Error = err.Error()
		} else {
			cfg.Connected = true
		}
		results = append(results, cfg)
	}
	return results
}

// SetActiveProvider restricts the router to only use the given provider by name.
// Pass empty string to allow any enabled provider.
func (r *Router) SetActiveProvider(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.activeName = name
}

// getActiveEntries returns the provider entries to try, in fallback order.
// If activeName is set, only the matching provider (by Name) is a candidate.
//
// Auto-disabled entries are skipped while at least one candidate is healthy —
// that is what auto-disable is for: stop paying a failing provider's latency
// when another can serve. When every candidate is disabled, they are all
// returned anyway. Refusing to try then (the old behavior) turned three
// consecutive failures of the only active provider — e.g. three 429s from a
// busy free-tier model — into a lockout: every message failed instantly with
// "no provider configured or all providers failed", without being sent,
// until the 5-minute health check re-enabled it. Found live against a fake
// provider.
func (r *Router) getActiveEntries() []*providerEntry {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var healthy, disabled []*providerEntry
	for _, entry := range r.providers {
		if r.activeName != "" && entry.cfg.Name != r.activeName {
			continue
		}
		// A web chat spends the person's real account allowance and takes
		// seconds to fail; it is used only when picked, never as a silent
		// fallback for another provider's error.
		if r.activeName == "" && IsOptInOnly(entry.cfg.Type) {
			continue
		}
		// Same for a CLI agent, which works on the person's files: a router that
		// holds nothing else was built for it, any other did not pick it.
		if r.activeName == "" && len(r.providers) > 1 && !AllowedAsFallback(entry.cfg.Type) {
			continue
		}
		if entry.disabled {
			disabled = append(disabled, entry)
		} else {
			healthy = append(healthy, entry)
		}
	}
	entries := healthy
	if len(entries) == 0 {
		entries = disabled
	}

	// Sort by descending priority to preserve fallback ordering.
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].cfg.Priority > entries[j].cfg.Priority
	})
	return entries
}

func (r *Router) recordFailure(entry *providerEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()

	entry.failCount++
	if entry.failCount >= 3 {
		entry.disabled = true
		logx.Printf("PROVIDER: %s auto-disabled after %d consecutive failures", entry.Name(), entry.failCount)
	}
}

// resetFailCount records a success: the counter restarts and an entry that
// had been auto-disabled is back in service (it just answered, so it has
// recovered — waiting for the next health check would keep skipping it).
func (r *Router) resetFailCount(entry *providerEntry) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry.failCount = 0
	if entry.disabled {
		entry.disabled = false
		logx.Printf("PROVIDER: %s answered again — re-enabled", entry.Name())
	}
}

// GetProvider returns an existing provider instance by name.
func (r *Router) GetProvider(name string) (Provider, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, entry := range r.providers {
		if entry.cfg.Name == name && !entry.disabled {
			return entry.Provider, true
		}
	}
	return nil, false
}

// ReenableProvider re-enables a previously auto-disabled provider by name.
func (r *Router) ReenableProvider(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, entry := range r.providers {
		if entry.cfg.Name == name {
			entry.disabled = false
			entry.failCount = 0
			logx.Printf("PROVIDER: %s re-enabled", name)
			return
		}
	}
}

// HasActiveProvider returns true if at least one provider is enabled and not disabled.
func (r *Router) HasActiveProvider() bool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, entry := range r.providers {
		if !entry.disabled {
			return true
		}
	}
	return false
}

// ReenableAllProviders re-enables all previously auto-disabled providers.
func (r *Router) ReenableAllProviders() {
	r.mu.Lock()
	defer r.mu.Unlock()

	for _, entry := range r.providers {
		entry.disabled = false
		entry.failCount = 0
	}
}

// isLiveEntry reports whether entry is still one of the router's current
// provider entries (by pointer identity). Callers must hold r.mu (read or
// write lock) when calling this.
func (r *Router) isLiveEntry(entry *providerEntry) bool {
	for _, e := range r.providers {
		if e == entry {
			return true
		}
	}
	return false
}

// contextCanceledOrDeadline returns true when err is a context.Canceled or
// context.DeadlineExceeded.  This can happen when a provider tracks context
// cancellation internally and surfaces it before the outer router sees it.
func contextCanceledOrDeadline(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// HealthCheck runs a periodic health check on all providers.
// It re-enables providers that recover.
func (r *Router) HealthCheck(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.mu.RLock()
			entries := r.providers
			r.mu.RUnlock()

			for _, entry := range entries {
				if !entry.disabled || Allowed(entry.cfg, "") != nil {
					continue
				}
				// Try to re-enable and test
				checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				_, err := entry.ListModels(checkCtx)
				cancel()

				if err == nil {
					r.mu.Lock()
					// A concurrent UpdateConfigs may have rebuilt r.providers
					// while we were doing I/O above, removing or replacing
					// this entry. Re-validate that the exact entry instance
					// is still live before mutating it, otherwise we'd be
					// writing to a copy that's no longer part of the actual
					// router state (and it would never actually get
					// re-enabled).
					if r.isLiveEntry(entry) {
						entry.disabled = false
						entry.failCount = 0
						r.mu.Unlock()
						logx.Printf("PROVIDER: %s recovered and re-enabled", entry.Name())
					} else {
						r.mu.Unlock()
						logx.Printf("PROVIDER: %s recovered but was removed/replaced by a config update, skipping re-enable", entry.Name())
					}
				}
			}
		}
	}
}
