package app

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"memo/internal/logx"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"memo/internal/apierr"
	"memo/internal/backupdata"
	"memo/internal/cloudsync"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/models"
	"memo/internal/sessions"
	"memo/internal/webchat"
)

// backupsDir returns the directory where pre-import snapshots are stored.
func backupsDir() string { return config.DataPath("backups") }

// ExportData packages all user data (except models) into a .memo zip archive.
func (a *App) ExportData(includeModels bool) ([]byte, error) {
	return a.exportData(includeModels, false)
}
func (a *App) ExportEncryptedData(includeModels bool, password string) ([]byte, error) {
	if len([]rune(password)) < 8 {
		return nil, apierr.Newf(apierr.BackupPasswordShort, "backup password must contain at least 8 characters")
	}
	blob, err := a.exportData(includeModels, true)
	if err != nil {
		return nil, err
	}
	return cloudsync.EncryptBackup(password, blob)
}
func (a *App) ImportEncryptedData(data []byte, password string) error {
	return a.RestoreBackup(data, password, false)
}

// RestoreBackup replaces the person's data with the content of a .memo file;
// password is empty for a file that was exported without one. A copy of the
// current data is made first. When that copy cannot be made nothing is
// touched and the error has the code apierr.SafetyCopyFailed: only the person
// can decide to go on without one, which is what withoutCopy says.
func (a *App) RestoreBackup(data []byte, password string, withoutCopy bool) error {
	if password != "" || cloudsync.IsEncryptedBackup(data) {
		blob, err := cloudsync.DecryptBackup(password, data)
		if apierr.Code(err) == apierr.BackupInvalid {
			return err
		}
		if err != nil {
			return apierr.Newf(apierr.BackupPasswordWrong, "backup password incorrect or archive damaged: %w", err)
		}
		data = blob
	}
	return a.importData(data, withoutCopy)
}
func (a *App) exportData(includeModels, portable bool) ([]byte, error) {
	sources, err := a.exportSources(includeModels)
	if err != nil {
		return nil, err
	}
	data, _, err := backupdata.ArchiveImages(sources, config.DataDir(), portable)
	if errors.Is(err, backupdata.ErrTooLarge) {
		err = apierr.New(apierr.BackupTooLarge, err)
	}
	return data, err
}

// exportSources writes what the databases still hold back into their files and
// returns what belongs into a backup.
func (a *App) exportSources(includeModels bool) ([]backupdata.Source, error) {
	a.storeMu.RLock()
	if a.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		err := a.store.Checkpoint(ctx)
		cancel()
		if err != nil {
			a.storeMu.RUnlock()
			return nil, fmt.Errorf("export: memory checkpoint: %w", err)
		}
	}
	a.storeMu.RUnlock()
	if err := a.checkpointTwin(context.Background()); err != nil {
		return nil, fmt.Errorf("export: twin checkpoint: %w", err)
	}
	memoryDir := config.DataPath("memory")
	a.cfgMu.RLock()
	if a.cfg != nil && a.cfg.Memory.PersistDir != "" {
		memoryDir = a.cfg.Memory.PersistDir
	}
	a.cfgMu.RUnlock()
	return backupdata.Sources(config.DataDir(), memoryDir, config.ConfigFilePath(), false, includeModels), nil
}

// resolveImportTarget maps a zip entry name (as written by ExportData) to its
// final on-disk destination, given the current data and config directories.
// ok is false for anything outside the three recognized top-level prefixes,
// or whose resolved target would escape its expected root — including via a
// crafted "../.." entry name in a foreign or tampered archive.
//
// dataDir/configDir are passed in (rather than read from the config package
// directly) so this stays a pure function: easy to unit test with fake
// roots, and immune to config.DataDir()'s process-wide sync.Once caching.
func resolveImportTarget(name, dataDir, configDir string) (target, root string, ok bool) {
	switch {
	case strings.HasPrefix(name, "sessions/"):
		root = dataDir
		target = filepath.Join(root, "sessions", strings.TrimPrefix(name, "sessions/"))
	case strings.HasPrefix(name, "data/"):
		root = dataDir
		target = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(name, "data/")))
	case strings.HasPrefix(name, "config/"):
		// This case was missing entirely before: ExportData writes
		// "config/config.yaml" (see below), but neither the "sessions/" nor
		// "data/" case matched it, so it fell into the old "default: target
		// = clean" branch — a path relative to the *process's current
		// working directory*, not any controlled root. The old escape-check
		// (relative to DataDir/DataPath, both siblings of ConfigDir, not
		// ancestors of it) then always rejected it as "escaping the data
		// directory", so every .memo import silently restored everything
		// except config.yaml — all settings (llama, sync, identity, memory,
		// API, learning, calendar) stayed on their pre-import values with no
		// error surfaced anywhere.
		root = configDir
		target = filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(name, "config/")))
	default:
		return "", "", false
	}

	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", false
	}
	return target, root, true
}

// ImportData restores user data from a .memo zip archive.
func (a *App) ImportData(data []byte) error {
	return a.importData(data, false)
}

func (a *App) importData(data []byte, withoutCopy bool) error {
	a.backupMu.Lock() // not while the daily copy reads the same files
	defer a.backupMu.Unlock()
	// Validate the archive first — before touching anything on disk.
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return apierr.Newf(apierr.BackupInvalid, "import: invalid zip: %w", err)
	}

	if !withoutCopy {
		if err := a.snapshotPreImport(); err != nil {
			return err
		}
	}

	// Two-phase import for atomicity. All archive entries are first extracted
	// into a private staging directory; only once EVERY entry has been staged
	// successfully do we move them into their live destinations. If staging
	// fails partway through, the live data directory is never touched — the
	// half-written staging dir is simply discarded, leaving the original files
	// (memory.db, providers.json, sessions, …) completely intact. This is a
	// stronger guarantee than relying on the pre-import snapshot for recovery.
	if err := os.MkdirAll(config.DataDir(), 0755); err != nil {
		return fmt.Errorf("import: mkdir data dir: %w", err)
	}
	// The staging dir lives inside the data dir so that the final moves are
	// same-filesystem renames (atomic, no cross-device copy).
	staging, err := os.MkdirTemp(config.DataDir(), ".import-staging-")
	if err != nil {
		return fmt.Errorf("import: create staging dir: %w", err)
	}
	// Always clean up: after a successful import the staging tree holds only
	// empty directories (files were renamed out); after a failure it still holds
	// partial data. Either way it must not linger under the data dir.
	defer os.RemoveAll(staging)

	// pending records staged-file → final-destination pairs, applied only after
	// the entire archive has been extracted without error.
	type pendingMove struct{ staged, target string }
	var pending []pendingMove
	var total int64

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}

		clean := filepath.Clean(filepath.FromSlash(f.Name))
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			continue
		}

		if f.UncompressedSize64 > 200<<20 || total+int64(f.UncompressedSize64) > 500<<20 {
			return apierr.Newf(apierr.BackupTooLarge, "import: archive exceeds size limit")
		}
		total += int64(f.UncompressedSize64)

		target, _, ok := resolveImportTarget(f.Name, config.DataDir(), config.ConfigDir())
		if !ok {
			continue
		}

		staged := filepath.Join(staging, clean)

		if err := os.MkdirAll(filepath.Dir(staged), 0755); err != nil {
			return fmt.Errorf("import: mkdir staging: %w", err)
		}

		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("import: open %s: %w", f.Name, err)
		}

		out, err := os.OpenFile(staged, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
		if err != nil {
			rc.Close()
			return fmt.Errorf("import: create staged %s: %w", f.Name, err)
		}

		var blob []byte
		blob, err = io.ReadAll(io.LimitReader(rc, 200<<20+1))
		if err == nil && len(blob) > 200<<20 {
			err = fmt.Errorf("entry exceeds 200 MB")
		}
		if err == nil {
			blob, err = backupdata.RestoreContent(f.Name, blob, config.DataDir(), target)
		}
		if err == nil {
			_, err = out.Write(blob)
		}
		rc.Close()
		cerr := out.Close()
		if err != nil {
			return fmt.Errorf("import: write staged %s: %w", f.Name, err)
		}
		if cerr != nil {
			return fmt.Errorf("import: close staged %s: %w", f.Name, cerr)
		}

		pending = append(pending, pendingMove{staged: staged, target: target})
	}
	if len(pending) == 0 {
		return apierr.Newf(apierr.BackupInvalid, "import: the archive holds no Memo data")
	}

	targets := make([]string, 0, len(pending))
	for _, m := range pending {
		targets = append(targets, m.target)
	}
	holdRestored(targets)
	a.closeStoresForRestore()

	// Phase 2: every entry is safely staged. Move each staged file into its live
	// destination. Renames are same-filesystem (staging lives inside the data
	// dir) so each is atomic. Should a rename fail here, the pre-import snapshot
	// taken above remains available for manual recovery.
	for _, m := range pending {
		if err := os.MkdirAll(filepath.Dir(m.target), 0755); err != nil {
			return fmt.Errorf("import: mkdir: %w", err)
		}
		if err := os.Rename(m.staged, m.target); err != nil {
			return fmt.Errorf("import: install %s: %w", m.target, err)
		}
	}

	// Re-initialize components after import
	a.sessionsMu.Lock()
	if a.sessions != nil {
		sm, err := sessions.NewManager(config.DataPath("sessions"))
		if err == nil {
			a.sessions = sm
		}
	}
	a.sessionsMu.Unlock()

	// Reload memory.db into a fresh *memory.Store. os.Rename replaces the
	// directory entry, but the live store still holds its original SQLite
	// file handle/inode open (Linux rename semantics don't invalidate an
	// already-open fd) — without this, the running app keeps reading and
	// writing the *old* memory.db until the next full restart, and the
	// freshly-imported memory.db just sits on disk unused. Mirrors the same
	// reinitMemoryStore call WipeAllData already makes after replacing the
	// store's backing file.
	a.clientMu.RLock()
	embClient := a.embeddingClient
	mainClient := a.client
	a.clientMu.RUnlock()
	client := embClient
	if client == nil {
		client = mainClient
	}
	if client != nil {
		a.reinitMemoryStore(client, a.cfg.API.EmbeddingModel)
	} else {
		logx.Printf("WARN: import: no embedding/main client available, memory store left on pre-import data until restart")
	}

	// providers.json/orchestra.json were just replaced on disk (both are
	// exported under "data/"), but without this the running app kept
	// serving chats through the pre-import in-memory router/conductor —
	// including a provider the import just removed still looking "active" —
	// until the next full restart.
	a.reinitProviderAndOrchestra()

	return nil
}

// holdRestored keeps the running app from writing its old settings over the
// files a restore is about to put in place; only the restart loads them. Chats
// and the provider settings are the exception: they are reloaded right after
// the restore, so what is in memory is the restored content already.
func holdRestored(files []string) {
	reloaded := []string{config.DataPath("providers.json"), config.DataPath("orchestra.json")}
	sessionsDir := config.DataPath("sessions") + string(filepath.Separator)
	var hold []string
	for _, f := range files {
		if slices.Contains(reloaded, f) || strings.HasPrefix(f, sessionsDir) {
			continue
		}
		hold = append(hold, f)
	}
	fileutil.HoldWrites(hold...)
}

// Close live SQLite handles before replacing files. Auxiliary stores stay
// closed until restart, as the restore UI already instructs. Keeping their
// pointers avoids racing background readers; operations return a closed DB
// error instead of writing stale WAL pages into restored data.
func (a *App) closeStoresForRestore() {
	if err := a.closeTwin(); err != nil {
		logx.Printf("restore: twin close: %v", err)
	}
	a.storeMu.Lock()
	if a.store != nil {
		if err := a.store.Close(); err != nil {
			logx.Printf("restore: memory close: %v", err)
		}
		a.store = nil
	}
	a.storeMu.Unlock()
	for _, close := range []func() error{
		func() error {
			if a.calendarStore != nil {
				return a.calendarStore.Close()
			}
			return nil
		},
		func() error {
			if a.observerStore != nil {
				return a.observerStore.Close()
			}
			return nil
		},
		func() error {
			if a.statsStore != nil {
				return a.statsStore.Close()
			}
			return nil
		},
		func() error {
			if a.mood != nil {
				return a.mood.Close()
			}
			return nil
		},
	} {
		if err := close(); err != nil {
			logx.Printf("restore: store close: %v", err)
		}
	}
	a.closeWhatsApp()
	a.waMu.Lock()
	if a.waMsgStore != nil {
		if err := a.waMsgStore.Close(); err != nil {
			logx.Printf("restore: WhatsApp store close: %v", err)
		}
	}
	a.waMu.Unlock()
}

// snapshotPreImport creates a timestamped backup of the current data in the
// dedicated backups/ subdirectory, then prunes old backups keeping the most
// recent maxImportBackups copies. An error means there is no copy.
func (a *App) snapshotPreImport() error {
	const maxImportBackups = 3

	dir := backupsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return apierr.Newf(apierr.SafetyCopyFailed, "import: safety copy: %w", err)
	}

	existing, err := a.ExportData(false)
	if err != nil {
		return apierr.Newf(apierr.SafetyCopyFailed, "import: safety copy: %w", err)
	}

	path := ""
	for stamp := time.Now(); ; stamp = stamp.Add(time.Second) { // never over an earlier copy
		path = filepath.Join(dir, importBackupPrefix+stamp.Format(importBackupTime)+importBackupSuffix)
		if _, err := os.Lstat(path); err != nil {
			break
		}
	}
	if err := fileutil.AtomicWrite(path, existing, 0600); err != nil {
		return apierr.Newf(apierr.SafetyCopyFailed, "import: safety copy: %w", err)
	}
	logx.Printf("import: snapshot saved → %s", path)

	pruneImportBackups(dir, maxImportBackups)
	return nil
}

// A safety copy is named pre_import_<local time>.zip; the daily copies follow
// the same pattern with their own beginning (auto_backup.go).
const (
	importBackupPrefix = "pre_import_"
	importBackupTime   = "20060102_150405"
	importBackupSuffix = ".zip"
)

// ListBackupCopies returns the copies Memo made by itself, newest first: one
// before each restore, so that a restore can be undone, and the daily ones.
func (a *App) ListBackupCopies() []models.BackupCopy {
	copies := []models.BackupCopy{}
	entries, err := os.ReadDir(backupsDir())
	if err != nil {
		return copies // no folder: no restore yet
	}
	for _, e := range entries {
		kind := "before_restore"
		stamp, ok := strings.CutPrefix(strings.TrimSuffix(e.Name(), importBackupSuffix), importBackupPrefix)
		if !ok {
			kind = "automatic"
			stamp, ok = strings.CutPrefix(strings.TrimSuffix(e.Name(), importBackupSuffix), autoBackupPrefix)
		}
		created, terr := time.ParseInLocation(importBackupTime, stamp, time.Local)
		info, ierr := e.Info()
		if !ok || terr != nil || ierr != nil || !info.Mode().IsRegular() {
			continue
		}
		copies = append(copies, models.BackupCopy{Name: e.Name(), Kind: kind, CreatedAt: created, Size: info.Size()})
	}
	slices.SortFunc(copies, func(x, y models.BackupCopy) int { return y.CreatedAt.Compare(x.CreatedAt) })
	return copies
}

// RestoreBackupCopy puts one of those copies back. The state it replaces is
// copied first too, so this can be undone in the same way.
func (a *App) RestoreBackupCopy(name string, withoutCopy bool) error {
	for _, c := range a.ListBackupCopies() { // only names from the list, never a path
		if c.Name != name {
			continue
		}
		data, err := os.ReadFile(filepath.Join(backupsDir(), c.Name))
		if err != nil {
			return fmt.Errorf("restore copy: %w", err)
		}
		return a.importData(data, withoutCopy)
	}
	return apierr.Newf(apierr.BackupNotFound, "restore copy: no copy named %q", name)
}

// pruneImportBackups removes the oldest pre_import_*.zip files, keeping only
// the most recent `keep` snapshots.
func pruneImportBackups(dir string, keep int) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	var snapshots []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "pre_import_") && strings.HasSuffix(e.Name(), ".zip") {
			snapshots = append(snapshots, filepath.Join(dir, e.Name()))
		}
	}

	// ReadDir returns entries sorted by name; our timestamp format is lexicographically
	// monotone, so oldest entries come first.
	sort.Strings(snapshots)

	for len(snapshots) > keep {
		old := snapshots[0]
		snapshots = snapshots[1:]
		if err := os.Remove(old); err != nil {
			logx.Printf("import: prune backup %s: %v", old, err)
		} else {
			logx.Printf("import: pruned old snapshot %s", old)
		}
	}
}

// wipePreserve is the set of top-level data-dir entries that survive a full
// wipe: the user's downloaded models plus the llama.cpp/runtime binaries, so a
// reset does not force a multi-hundred-MB re-download. Everything else under
// the data dir (sessions, memory, whatsapp, providers, mood, calendar,
// profile, permissions, skills, datasets, backups, the Tailscale identity…) is
// removed. The app names what stays (l10n backup_wipe_keeps): keep both in step.
var wipePreserve = map[string]bool{
	"models":      true, // downloaded GGUF models
	"bin":         true, // llama.cpp binaries
	"binaries":    true, // downloaded runtime binaries
	"tmp_llama":   true, // llama.cpp build/extract scratch
	".machine-id": true, // opens Drive backups made without a passphrase
}

// wipedConfig is the config after a wipe: the defaults, plus what describes
// this installation rather than the person — ports, engine choice, where the
// models and programs are, the display language.
func wipedConfig(old config.AppConfig) config.AppConfig {
	cfg := *config.Default()
	cfg.API.EmbeddingModel = old.API.EmbeddingModel
	cfg.Identity.UILanguage = old.Identity.UILanguage
	cfg.Memory.PersistDir = old.Memory.PersistDir
	cfg.Memory.EmbeddingDimension = old.Memory.EmbeddingDimension
	cfg.Memory.EmbeddingModelRepo = old.Memory.EmbeddingModelRepo
	cfg.Memory.EmbeddingModelFile = old.Memory.EmbeddingModelFile
	cfg.Memory.EmbeddingModelPath = old.Memory.EmbeddingModelPath
	cfg.RemoteAccess.Port = old.RemoteAccess.Port
	cfg.Llama = old.Llama
	cfg.Whisper.BinaryPath = old.Whisper.BinaryPath
	cfg.Whisper.ModelPath = old.Whisper.ModelPath
	cfg.TTS.BinaryPath = old.TTS.BinaryPath
	return cfg
}

// holdWiped keeps running parts of Memo from writing what they still remember
// back into the emptied data folder. Chats, memory and the provider settings
// start over right away, so they stay writable.
func holdWiped() {
	hold := []string{config.ConfigFilePath(), config.DataPath("mail"), config.DataPath("projects.json")}
	for _, name := range backupdata.RootFiles {
		if name != "providers.json" && name != "orchestra.json" && name != "machine.key" && name != "session.key" {
			hold = append(hold, config.DataPath(name))
		}
	}
	for _, name := range backupdata.DataDirectories {
		if name != "memory" {
			hold = append(hold, config.DataPath(name))
		}
	}
	fileutil.HoldWrites(hold...)
}

// removeOutsideData deletes the person's files that the settings keep outside
// the data directory. Only files Memo itself writes there: the folder may hold
// other things.
func removeOutsideData(root string, old config.AppConfig) []error {
	var errs []error
	outside := func(path string) bool {
		absRoot, err1 := filepath.Abs(root)
		abs, err2 := filepath.Abs(path)
		if path == "" || err1 != nil || err2 != nil {
			return false
		}
		rel, err := filepath.Rel(absRoot, abs)
		return err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
	}
	var files []string
	if outside(old.Memory.PersistDir) {
		for _, name := range []string{"memory.db", "memory.db-wal", "memory.db-shm"} {
			files = append(files, filepath.Join(old.Memory.PersistDir, name))
		}
	}
	if outside(old.Sync.TokenPath) {
		files = append(files, old.Sync.TokenPath)
	}
	for _, f := range files {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			errs = append(errs, err)
		}
	}
	return errs
}

// WipeAllData removes ALL user data: everything in the data directory except
// the downloaded models and the llama/runtime binaries, and every setting in
// config.yaml that belongs to the person (names, prompts, passwords, tokens,
// client secrets). This is a true factory reset of personal state, not just
// memory. Every way in from outside is closed: the accounts that guarded them
// are gone.
func (a *App) WipeAllData() error {
	a.backupMu.Lock()
	defer a.backupMu.Unlock()
	root := config.DataDir()
	a.stopTailscale() // its identity lives in the data directory
	a.stopNgrok()
	a.syncMu.Lock()
	oldSync := a.syncManager
	a.syncManager = nil
	a.syncMu.Unlock()
	if oldSync != nil {
		oldSync.Stop()
	}
	if err := a.DisconnectClaudeCodeCLI(); err != nil {
		logx.Printf("WARN: wipe: Claude Code keeps pointing at Memo: %v", err)
	}
	// These keep their sign-ins in the data directory and would write them back.
	a.stopSubscriptions()
	webchat.CloseAll()
	if err := a.closeTwin(); err != nil {
		return fmt.Errorf("wipe: twin close: %w", err)
	}

	// Close every store that holds an open handle into a directory we're
	// about to delete. On Linux, os.RemoveAll happily unlinks a file that's
	// still open (the inode just stays around until the last fd closes), so
	// this was never needed there — but on Windows, deleting a file with an
	// open handle fails outright ("used by another process"), which is why
	// wiping all data worked on Linux and silently errored out on Windows
	// the moment memory/calendar/stats/observer/mood/WhatsApp data existed.
	a.storeMu.Lock()
	oldMemStore := a.store
	a.store = nil
	a.storeMu.Unlock()
	if oldMemStore != nil {
		if err := oldMemStore.Close(); err != nil {
			logx.Printf("WARN: wipe: memory store close: %v", err)
		}
	}
	if a.observerStore != nil {
		if err := a.observerStore.Close(); err != nil {
			logx.Printf("WARN: wipe: observer store close: %v", err)
		}
		a.observerStore = nil
	}
	if a.calendarStore != nil {
		if err := a.calendarStore.Close(); err != nil {
			logx.Printf("WARN: wipe: calendar store close: %v", err)
		}
		a.calendarStore = nil
	}
	if a.statsStore != nil {
		if err := a.statsStore.Close(); err != nil {
			logx.Printf("WARN: wipe: stats store close: %v", err)
		}
		a.statsStore = nil
	}
	if a.mood != nil {
		if err := a.mood.Close(); err != nil {
			logx.Printf("WARN: wipe: mood store close: %v", err)
		}
		a.mood = nil
	}
	// observerStore/calendarStore/statsStore/mood have no dedicated mutex
	// (unlike store/sessions/waMsgStore) — until this method, they were only
	// ever set once at Startup and never reassigned, so no concurrent writer
	// existed. A background reader (the observer analyzer, the calendar
	// reminder loop) racing this exact nil-out could see a closed store and
	// get a "database is closed" error back from its own already-handled
	// error path, but not corrupt state. Accepted as-is: adding real
	// synchronization for a factory-reset action that's rare and
	// user-initiated wasn't judged worth a locking pass across every read
	// site in learning.go/routine.go/llm.go/settings.go.
	a.closeWhatsApp() // also resets whatsAppSessionID, appropriate for a full wipe
	a.waMu.Lock()
	if a.waMsgStore != nil {
		if err := a.waMsgStore.Close(); err != nil {
			logx.Printf("WARN: wipe: whatsapp message store close: %v", err)
		}
		a.waMsgStore = nil
	}
	a.waMu.Unlock()

	entries, err := os.ReadDir(root)
	if err != nil {
		return fmt.Errorf("wipe: read data dir: %w", err)
	}
	var failed []error
	for _, e := range entries {
		name := e.Name()
		if wipePreserve[name] || name == "providers.example.json" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			failed = append(failed, err) // one locked file must not save the rest
		}
	}

	fileutil.ReleaseWrites() // a restore before this wipe holds config.yaml
	var old config.AppConfig
	if err := a.updateConfig(func(cfg *config.AppConfig) {
		old = *cfg
		*cfg = wipedConfig(old)
	}); err != nil {
		failed = append(failed, err)
	}
	failed = append(failed, removeOutsideData(root, old)...)
	holdWiped()
	a.remoteAuthMu.Lock()
	a.sessionKey = nil
	a.remoteAuthMu.Unlock()

	// Calendar/observer/stats/WhatsApp are left uninitialized here (nil) —
	// every call site already guards on nil and no-ops, so a restart is
	// needed to bring those back, but nothing crashes in the meantime. Only
	// the memory store gets the full immediate re-init treatment below,
	// since it's on the hot path of every chat turn.
	a.sessionsMu.Lock()
	if a.sessions != nil {
		sm, err := sessions.NewManager(config.DataPath("sessions"))
		if err == nil {
			a.sessions = sm
		}
	}
	a.sessionsMu.Unlock()

	// Re-create the memory store so the freshly-deleted DB is rebuilt.
	// Without this, a.store stays nil and every subsequent save/retrieve
	// fails with "store not initialized" until the app is restarted.
	// Prefer the dedicated embedding client; fall back to the main client.
	a.clientMu.RLock()
	embClient := a.embeddingClient
	mainClient := a.client
	a.clientMu.RUnlock()
	client := embClient
	if client == nil {
		client = mainClient
	}
	if client != nil {
		a.reinitMemoryStore(client, a.cfg.API.EmbeddingModel)
	} else {
		a.storeMu.Lock()
		a.store = nil
		a.storeMu.Unlock()
		logx.Info("WARN: wipe: no embedding/main client available, memory store left uninitialized")
	}
	a.reinitProviderAndOrchestra() // the old API keys are still in memory

	if ws := a.getWebServer(); ws != nil && !a.networkClosed() {
		// Not before the answer is out: the person may be connected from
		// another device.
		time.AfterFunc(restartGrace, func() {
			if err := a.SetRemoteAccess(false, ws.GetPort()); err != nil {
				logx.Printf("WARN: wipe: closing remote access: %v", err)
			}
		})
	}

	if len(failed) > 0 {
		return apierr.Newf(apierr.WipeIncomplete, "wipe: %w", errors.Join(failed...))
	}
	logx.Info("All user data wiped")
	return nil
}
