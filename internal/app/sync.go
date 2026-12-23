package app

import (
	"context"
	"fmt"
	"memo/internal/logx"
	"os"
	"strings"
	"time"

	"memo/internal/apierr"
	"memo/internal/cloudsync"
	"memo/internal/config"
	"memo/internal/models"
	"memo/internal/sessions"
)

func (a *App) resolveSyncCredentials() (string, string) {
	clientID := strings.TrimSpace(a.cfg.Sync.ClientID)
	clientSecret := strings.TrimSpace(a.cfg.Sync.ClientSecret)
	if clientID == "" {
		clientID = strings.TrimSpace(os.Getenv("MEMO_GOOGLE_CLIENT_ID"))
	}
	if clientSecret == "" {
		clientSecret = strings.TrimSpace(os.Getenv("MEMO_GOOGLE_CLIENT_SECRET"))
	}
	return clientID, clientSecret
}

func (a *App) ensureSyncManager() error {
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm != nil {
		return nil
	}
	clientID, clientSecret := a.resolveSyncCredentials()
	if clientID == "" || clientSecret == "" {
		return apierr.Newf(apierr.SyncNotConfigured, "cloud sync OAuth credentials missing (set MEMO_GOOGLE_CLIENT_ID and MEMO_GOOGLE_CLIENT_SECRET in app environment)")
	}
	a.syncMu.Lock()
	defer a.syncMu.Unlock()
	if a.syncManager != nil {
		return nil
	}
	a.syncManager = cloudsync.New(
		a.lifecycleCtx,
		a.cfg.Memory.PersistDir,
		a.cfg.Sync.Passphrase,
		a.cfg.Sync.IntervalMessages,
		clientID,
		clientSecret,
		a.cfg.Sync.TokenPath,
	)
	a.syncManager.SetBackupPaths(config.DataDir(), config.ConfigFilePath())
	a.wireSyncRestoreHooks(a.syncManager)
	return nil
}

// wireSyncRestoreHooks closes the live memory store before a cloud restore
// overwrites memory.db and re-opens it afterwards. Without this the open SQLite
// connection's stale WAL/SHM survive the rename, corrupting the restored DB.
func (a *App) wireSyncRestoreHooks(sm *cloudsync.Manager) {
	if sm == nil {
		return
	}
	// Route archive()'s pre-backup WAL checkpoints through the live stores
	// instead of cloudsync opening its own raw connection to the same
	// files — see BUG_REPORT.md P1-4. Guarded by storeMu (same lock
	// BeforeRestore below takes) since this runs from cloudsync's own
	// background goroutine and could otherwise race a.store being closed
	// and nilled out for a restore.
	sm.CheckpointMemoryDB = func(ctx context.Context) error {
		a.storeMu.RLock()
		store := a.store
		a.storeMu.RUnlock()
		if store == nil {
			return nil
		}
		return store.Checkpoint(ctx)
	}
	sm.CheckpointMoodDB = func(ctx context.Context) error {
		if a.mood == nil {
			return nil
		}
		return a.mood.Checkpoint(ctx)
	}
	sm.CheckpointTwinDB = a.checkpointTwin
	sm.BeforeRestore = func(files []string) error {
		a.backupMu.Lock() // the daily copy may be reading these files
		defer a.backupMu.Unlock()
		// Same order as a restore from a file: copy what is here, then let go
		// of the files that are about to be replaced.
		if !a.restoreWithoutCopy.Swap(false) {
			if err := a.snapshotPreImport(); err != nil {
				return err
			}
		}
		holdRestored(files)
		a.closeStoresForRestore()
		return nil
	}
	sm.AfterRestore = func() {
		a.clientMu.RLock()
		client := a.client
		if a.embeddingClient != nil {
			client = a.embeddingClient // still running: keep using it
		}
		a.clientMu.RUnlock()
		a.reinitMemoryStore(client, a.cfg.API.EmbeddingModel)

		// Cloud restore also overwrites sessions/*.json, providers.json and
		// orchestra.json (see sync_manager.go's restoreZip), but until now
		// only the memory store was reloaded — the running app kept using
		// its pre-restore in-memory sessions manager, provider router and
		// orchestra conductor until the next full restart. Same reinit
		// ImportData calls after a local .memo import.
		a.sessionsMu.Lock()
		if a.sessions != nil {
			if newSm, err := sessions.NewManager(config.DataPath("sessions")); err == nil {
				a.sessions = newSm
			} else {
				logx.Printf("WARN: cloud restore: sessions reinit: %v", err)
			}
		}
		a.sessionsMu.Unlock()

		a.reinitProviderAndOrchestra()
	}
}

// CheckSyncAuth reports whether the cloud sync manager is authenticated.
func (a *App) CheckSyncAuth() bool {
	if err := a.ensureSyncManager(); err != nil {
		return false
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm == nil {
		return false
	}
	return sm.IsAuthenticated()
}

// CheckAuth is an alias for CheckSyncAuth exposed for cloud sync UI logic.
func (a *App) CheckAuth() bool {
	return a.CheckSyncAuth()
}

// StartSyncAuth starts the OAuth2 loopback flow and returns the URL to open.
func (a *App) StartSyncAuth() (string, error) {
	if err := a.ensureSyncManager(); err != nil {
		return "", err
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm == nil {
		return "", fmt.Errorf("sync manager not initialized")
	}
	url, err := sm.StartAuthFlow()
	if err != nil {
		return "", err
	}
	return url, nil
}

// readySyncManager returns the sync manager when nothing runs on it.
func (a *App) readySyncManager() (*cloudsync.Manager, error) {
	if err := a.ensureSyncManager(); err != nil {
		return nil, err
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm == nil {
		return nil, apierr.Newf(apierr.SyncNotConfigured, "cloud sync is not set up")
	}
	if sm.Status().Op != "" {
		return nil, apierr.Newf(apierr.SyncBusy, "a cloud backup or restore is already running")
	}
	return sm, nil
}

// TriggerSync starts a backup upload in the background; SyncStatus tells how
// it went.
func (a *App) TriggerSync() error {
	sm, err := a.readySyncManager()
	if err != nil {
		return err
	}
	sm.TriggerNow()
	return nil
}

// PullSync starts restoring the latest cloud backup in the background;
// SyncStatus tells how it went. withoutCopy is the person's decision to go on
// although no copy of the current data can be made (see RestoreBackup).
func (a *App) PullSync(withoutCopy bool) error {
	sm, err := a.readySyncManager()
	if err != nil {
		return err
	}
	a.restoreWithoutCopy.Store(withoutCopy)
	sm.TriggerPullNow()
	return nil
}

// SyncStatus reports what the cloud backup does now and how it went last time.
func (a *App) SyncStatus() models.SyncStatus {
	if err := a.ensureSyncManager(); err != nil {
		return models.SyncStatus{}
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm == nil {
		return models.SyncStatus{}
	}
	return sm.Status()
}

// SyncNow runs push then pull in background.
func (a *App) SyncNow() {
	if err := a.ensureSyncManager(); err != nil {
		a.emitEvent("sync:error", err.Error())
		return
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm != nil {
		// "Go on without a copy" was said to an earlier restore, not to this one.
		a.restoreWithoutCopy.Store(false)
		sm.TriggerFullSyncNow()
	}
}

// GetSyncAccount returns Google account identity for the connected sync session.
func (a *App) GetSyncAccount() interface{} {
	if err := a.ensureSyncManager(); err != nil {
		return SyncAccount{Authenticated: false}
	}
	a.syncMu.RLock()
	sm := a.syncManager
	a.syncMu.RUnlock()
	if sm == nil {
		return SyncAccount{Authenticated: false}
	}
	if !sm.IsAuthenticated() {
		return SyncAccount{Authenticated: false}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	acc, err := sm.GetAccountInfo(ctx)
	if err != nil {
		logx.Printf("cloud sync account info: %v", err)
		return SyncAccount{Authenticated: true}
	}
	return SyncAccount{
		Authenticated: true,
		Name:          acc.Name,
		Email:         acc.Email,
	}
}

// GetSyncSettings returns the current sync configuration.
func (a *App) GetSyncSettings() interface{} {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Sync
}

// UpdateSyncSettings saves updated sync credentials and re-creates the sync manager.
func (a *App) UpdateSyncSettings(enabled bool, clientID, clientSecret, passphrase, tokenPath string, intervalMessages int) error {
	if tokenPath == "" {
		tokenPath = config.DataPath("sync_token.json")
	}
	if intervalMessages <= 0 {
		intervalMessages = 50
	}

	if err := a.updateConfig(func(cfg *config.AppConfig) {
		cfg.Sync.Enabled = enabled
		cfg.Sync.ClientID = strings.TrimSpace(clientID)
		cfg.Sync.ClientSecret = strings.TrimSpace(clientSecret)
		cfg.Sync.Passphrase = passphrase
		cfg.Sync.TokenPath = strings.TrimSpace(tokenPath)
		cfg.Sync.IntervalMessages = intervalMessages
	}); err != nil {
		return err
	}

	resolvedClientID, resolvedClientSecret := a.resolveSyncCredentials()
	a.syncMu.Lock()
	oldSM := a.syncManager
	if a.cfg.Sync.Enabled && resolvedClientID != "" && resolvedClientSecret != "" {
		a.syncManager = cloudsync.New(
			a.lifecycleCtx,
			a.cfg.Memory.PersistDir,
			a.cfg.Sync.Passphrase,
			a.cfg.Sync.IntervalMessages,
			resolvedClientID,
			resolvedClientSecret,
			a.cfg.Sync.TokenPath,
		)
		a.syncManager.SetBackupPaths(config.DataDir(), config.ConfigFilePath())
		a.wireSyncRestoreHooks(a.syncManager)
	} else {
		a.syncManager = nil
	}
	a.syncMu.Unlock()
	if oldSM != nil {
		oldSM.Stop()
	}
	return nil
}

// DisconnectSync revokes the local OAuth token and resets the sync manager.
func (a *App) DisconnectSync() error {
	tokenPath := a.cfg.Sync.TokenPath
	if tokenPath == "" {
		tokenPath = config.DataPath("sync_token.json")
	}
	if err := os.Remove(tokenPath); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("disconnect sync: remove token: %w", err)
	}
	a.syncMu.Lock()
	oldSM := a.syncManager
	a.syncManager = nil
	a.syncMu.Unlock()
	if oldSM != nil {
		oldSM.Stop()
	}
	return nil
}
