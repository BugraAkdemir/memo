package app

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"io"
	"memo/internal/logx"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"memo/internal/backupdata"
	"memo/internal/cloudsync"
	"memo/internal/config"
	"memo/internal/fileutil"
	"memo/internal/sessions"
)

// backupsDir returns the directory where pre-import snapshots are stored.
func backupsDir() string { return config.DataPath("backups") }

// ExportData packages all user data (except models) into a .memo zip archive.
func (a *App) ExportData(includeModels bool) ([]byte, error) {
	return a.exportData(includeModels, false)
}
func (a *App) ExportEncryptedData(includeModels bool, password string) ([]byte, error) {
	if len([]rune(password)) < 8 {
		return nil, fmt.Errorf("backup password must contain at least 8 characters")
	}
	blob, err := a.exportData(includeModels, true)
	if err != nil {
		return nil, err
	}
	return cloudsync.EncryptBackup(password, blob)
}
func (a *App) ImportEncryptedData(data []byte, password string) error {
	blob, err := cloudsync.DecryptBackup(password, data)
	if err != nil {
		return fmt.Errorf("backup password incorrect or archive damaged: %w", err)
	}
	return a.ImportData(blob)
}
func (a *App) exportData(includeModels, portable bool) ([]byte, error) {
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
	data, _, err := backupdata.ArchiveImages(backupdata.Sources(config.DataDir(), memoryDir, config.ConfigFilePath(), false, includeModels), config.DataDir(), portable)
	return data, err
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
	// Validate the archive first — before touching anything on disk.
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("import: invalid zip: %w", err)
	}

	// Snapshot existing data into the dedicated backups subdirectory.
	// Non-fatal: a failed snapshot logs a warning but does not block the import.
	a.snapshotPreImport()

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
			return fmt.Errorf("import: archive exceeds size limit")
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
			blob, err = backupdata.RestoreContent(f.Name, blob, config.DataDir())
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
// recent maxImportBackups copies.
func (a *App) snapshotPreImport() {
	const maxImportBackups = 3

	dir := backupsDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		logx.Printf("import: snapshot: mkdir %s: %v", dir, err)
		return
	}

	existing, err := a.ExportData(false)
	if err != nil {
		logx.Printf("import: snapshot: export failed (proceeding anyway): %v", err)
		return
	}

	name := fmt.Sprintf("pre_import_%s.zip", time.Now().Format("20060102_150405"))
	path := filepath.Join(dir, name)
	if err := fileutil.AtomicWrite(path, existing, 0600); err != nil {
		logx.Printf("import: snapshot: write failed (proceeding anyway): %v", err)
		return
	}
	logx.Printf("import: snapshot saved → %s", path)

	pruneImportBackups(dir, maxImportBackups)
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
// profile, permissions, skills, datasets, backups…) is removed.
var wipePreserve = map[string]bool{
	"models":      true, // downloaded GGUF models
	"bin":         true, // llama.cpp binaries
	"binaries":    true, // downloaded runtime binaries
	"tmp_llama":   true, // llama.cpp build/extract scratch
	"tailscale":   true, // tsnet state
	".machine-id": true, // cloud sync machine identity (encryption key derivation)
}

// WipeAllData removes ALL user data under the data directory except the
// downloaded models and the llama/runtime binaries. This is a true factory
// reset of personal state, not just memory.
func (a *App) WipeAllData() error {
	root := config.DataDir()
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
	for _, e := range entries {
		name := e.Name()
		if wipePreserve[name] || name == "providers.example.json" {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			return fmt.Errorf("wipe: %s: %w", name, err)
		}
	}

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

	logx.Info("All user data wiped")
	return nil
}
