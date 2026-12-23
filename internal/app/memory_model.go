// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"time"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/modelstore"
)

// The memory model (84 MB) is fetched by Memo itself, because nothing is
// remembered without it. It is an ordinary download of the model store: visible,
// checked, cancellable, and the same one that the setup and the Models screen
// start.

// setupGrace is how long after its start Memo waits for a setup wizard to show up
// before it fetches the memory model on its own.
const setupGrace = 2 * time.Minute

// memoryModelRetry are the pauses after failed downloads; the last one repeats.
var memoryModelRetry = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute}

// setupPending reports whether the person may still be asked about the memory
// model: a setup wizard is open, or Memo has just started and one may appear. A
// server or a terminal without a wizard is never asked, so it stops waiting.
func (a *App) setupPending() bool {
	if a.GetOnboardingComplete() {
		return false
	}
	return a.setupSeen.Load() || time.Since(a.startedAt) < setupGrace
}

// fetchMemoryModel downloads the memory model and waits for it, true when it is
// there. The caller holds embeddingMu, ctx ends when memory is switched off.
func (a *App) fetchMemoryModel(ctx context.Context, repoID, filename string) bool {
	if time.Now().Before(a.memoryModelNext) || a.setupPending() {
		return false
	}
	err := a.modelStore.DownloadModel(repoID, filename, 0)
	started := err == nil
	if err == nil || errors.Is(err, modelstore.ErrInFlight) {
		if started {
			logx.Printf("Downloading the memory model %s/%s ...", repoID, filename)
			a.emitEvent("memory:downloading", filename)
		}
		err = a.modelStore.WaitDownload(ctx, repoID, filename)
	}
	switch {
	case err == nil:
		a.memoryModelFailures = 0
		return true
	case ctx.Err() != nil:
		if started && !a.memoryModelWanted() {
			a.modelStore.CancelDownload(repoID, filename)
		}
		return false // at the end of Memo what arrived stays for the next start
	case errors.Is(err, context.Canceled):
		// The person cancelled it: ask for it no more, today or at the next start.
		logx.Info("MEMORY: the download of the memory model was cancelled, memory search stays off")
		if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Memory.EmbeddingAutoStart = false }); err != nil {
			logx.Printf("MEMORY: could not save that: %v", err)
		}
		return false
	}
	pause := memoryModelRetry[min(a.memoryModelFailures, len(memoryModelRetry)-1)]
	a.memoryModelFailures++
	a.memoryModelNext = time.Now().Add(pause)
	logx.Printf("WARN: the memory model could not be downloaded, next attempt in %v: %v", pause, err)
	return false
}

// memoryModelWanted reports whether memory is on and its model was not declined.
func (a *App) memoryModelWanted() bool {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Memory.MemoryEnabled && a.cfg.Memory.EmbeddingAutoStart
}
