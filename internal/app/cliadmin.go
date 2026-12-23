package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"memo/internal/config"
	"memo/internal/logx"
	"memo/internal/updater"
)

// memoHomeDir returns ~/.memo — the writable root run_memo.sh/get-memo.sh
// use for the CLI binary, engine binaries, and (via MEMO_DATA_DIR) all
// persistent data. Windows has no equivalent: memo.exe living in {app},
// added to PATH by installer.iss, is the install — there's no separate
// CLI wrapper to manage this way.
func memoHomeDir() (string, error) {
	if runtime.GOOS == "windows" {
		return "", fmt.Errorf("Windows'ta ayrı bir CLI kurulumu yok — memo.exe uygulamanın kendisi, Programlar'dan kaldırın")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".memo"), nil
}

// programIsTheSystems refuses what would put a second Memo beside the one the
// operating system brought, or take that one away.
func (a *App) programIsTheSystems() error {
	if mode, _, _ := classifyInstall(a.installFacts()); mode != updater.ModeSystem {
		return nil
	}
	return &WordedError{code: "updated_by_system", cause: errors.New("this Memo came with the system"), text: a.t(
		"Memo bu bilgisayara sistemle birlikte geldi; programını ve memo komutunu sistem yönetir.",
		"Memo came to this computer with the system, which looks after the program and the memo command.")}
}

// RemoveCLI deletes the terminal `memo` entry points (~/.local/bin/memo and
// ~/.memo/bin/memo) without touching config, data, or the desktop app.
func (a *App) RemoveCLI() error {
	if err := a.programIsTheSystems(); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	memoHome, err := memoHomeDir()
	if err != nil {
		return err
	}

	if err := os.Remove(filepath.Join(home, ".local", "bin", "memo")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf(a.t("~/.local/bin/memo kaldırılamadı: %w", "~/.local/bin/memo could not be removed: %w"), err)
	}
	if err := os.Remove(filepath.Join(memoHome, "bin", "memo")); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf(a.t("~/.memo/bin/memo kaldırılamadı: %w", "~/.memo/bin/memo could not be removed: %w"), err)
	}

	logx.Info("CLI kaldırıldı")
	return nil
}

// ReinstallCLI re-copies the currently running binary onto ~/.memo/bin/memo
// and rewrites the ~/.local/bin/memo wrapper — the same "install the CLI"
// step run_memo.sh performs on every desktop-app launch, exposed as a
// manual action for when the terminal `memo` command is stale or broken
// (e.g. it still points at a build from before the last rebuild).
func (a *App) ReinstallCLI() error {
	if err := a.programIsTheSystems(); err != nil {
		return err
	}
	memoHome, err := memoHomeDir()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf(a.t("Memo'nun çalışan dosyası bulunamadı: %w", "Memo's running program file was not found: %w"), err)
	}

	binDir := filepath.Join(memoHome, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return err
	}
	targetBinary := filepath.Join(binDir, "memo")
	// Remove first: if this ever ended up a symlink (as ~/.local/bin/memo
	// once did, before the wrapper approach), writing through it instead
	// of replacing it would silently corrupt whatever it pointed at.
	os.Remove(targetBinary)
	if err := copyFile(exe, targetBinary); err != nil {
		return fmt.Errorf(a.t("memo komutu kopyalanamadı: %w", "the memo command could not be copied: %w"), err)
	}
	if err := os.Chmod(targetBinary, 0755); err != nil {
		return err
	}

	localBin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(localBin, 0755); err != nil {
		return err
	}
	wrapperPath := filepath.Join(localBin, "memo")
	os.Remove(wrapperPath)
	wrapper := fmt.Sprintf("#!/bin/bash\nexport MEMO_DATA_DIR=%q\nexec %q \"$@\"\n",
		filepath.Join(memoHome, "data"), targetBinary)
	if err := os.WriteFile(wrapperPath, []byte(wrapper), 0755); err != nil {
		return fmt.Errorf(a.t("memo komutu yazılamadı: %w", "the memo command could not be written: %w"), err)
	}

	logx.Info("CLI yeniden yüklendi")
	return nil
}

// UninstallMemo removes the CLI entry points and everything under the data
// directory (config, sessions, WhatsApp, memory unless keepMemory, models,
// engine binaries). It does not stop the currently running process — the
// caller is expected to shut down afterward, since the app's own working
// files are being removed out from under it.
//
// On Windows there's no ~/.memo tree to remove; this wipes the ProgramData
// data/config dirs and, best-effort, launches the Inno Setup uninstaller
// (unins000.exe, always generated next to the installed exe) so Windows
// users get a real "remove program" rather than just a data wipe.
//
// With keepMemory the memory folder is saved first and the place it was saved to
// is returned ("" when there was none). When it cannot be saved nothing at all is
// removed: "keep my memory" must never end with the memory gone.
func (a *App) UninstallMemo(keepMemory bool) (string, error) {
	if err := a.programIsTheSystems(); err != nil {
		return "", err
	}
	dataDir := config.DataDir()
	configDir := config.ConfigDir()

	backup := ""
	if keepMemory {
		var err error
		if backup, err = a.backUpMemoryForUninstall(dataDir); err != nil {
			return "", err
		}
	}
	// Its backup lives in the config folder that is about to go.
	if err := a.DisconnectClaudeCodeCLI(); err != nil {
		logx.Printf("WARN: uninstall: Claude Code keeps pointing at Memo: %v", err)
	}

	if runtime.GOOS == "windows" {
		// Windows refuses to delete a file somebody still has open.
		a.closeStoresForRestore()
		if err := os.RemoveAll(dataDir); err != nil {
			return backup, a.uninstallRemoveError(dataDir, backup, err)
		}
		if err := os.RemoveAll(configDir); err != nil {
			return backup, a.uninstallRemoveError(configDir, backup, err)
		}
		launchWindowsUninstaller()
		logx.Info("Memo verileri kaldırıldı (Windows uygulama kaldırıcısı tetiklendi)")
		return backup, nil
	}

	home, err := os.UserHomeDir()
	if err != nil {
		return backup, err
	}
	memoHome, err := memoHomeDir()
	if err != nil {
		return backup, err
	}
	os.Remove(filepath.Join(home, ".local", "bin", "memo"))
	// The starter scripts/get-memo.sh puts into ~/Applications on a Mac; without
	// ~/.memo it would do nothing.
	for _, name := range []string{"Memo.app", "Memo AI.app"} {
		starter := filepath.Join(home, "Applications", name)
		if _, err := os.Stat(filepath.Join(starter, "Contents", "MacOS", "memo-launcher")); err == nil {
			os.RemoveAll(starter)
		}
	}
	if err := os.RemoveAll(memoHome); err != nil {
		return backup, a.uninstallRemoveError(memoHome, backup, err)
	}

	logx.Info("Memo kaldırıldı")
	return backup, nil
}

// uninstallRemoveError says which folder could not be removed and, when the memory
// was already moved to safety, where it is now.
func (a *App) uninstallRemoveError(dir, backup string, cause error) error {
	text := fmt.Sprintf(a.t("%s klasörü tamamen silinemedi: %v.", "The folder %s could not be removed completely: %v."), dir, cause)
	if backup != "" {
		text += " " + fmt.Sprintf(a.t("Hafızan güvende: %s", "Your memory is safe in %s"), backup)
	}
	return &WordedError{code: "uninstall_remove_failed", cause: cause, text: text}
}

// backUpMemoryForUninstall closes the memory database, saves its folder and returns
// where to. On failure the database is opened again, so Memo keeps working.
func (a *App) backUpMemoryForUninstall(dataDir string) (string, error) {
	// An open database can neither be renamed on Windows nor copied safely.
	a.storeMu.Lock()
	store := a.store
	a.store = nil
	a.storeMu.Unlock()
	if store != nil {
		if err := store.Close(); err != nil {
			logx.Printf("WARN: uninstall: memory store close: %v", err)
		}
	}

	backup, err := preserveMemoryDir(dataDir)
	if err == nil {
		return backup, nil
	}
	logx.Printf("uninstall stopped, the memory could not be saved: %v", err)
	if store != nil {
		a.clientMu.RLock()
		client := a.embeddingClient
		if client == nil {
			client = a.client
		}
		a.clientMu.RUnlock()
		if client != nil {
			a.reinitMemoryStore(client, a.cfg.API.EmbeddingModel)
		}
	}
	return "", &WordedError{code: "uninstall_backup_failed", cause: err, text: fmt.Sprintf(a.t(
		"Hafızan yedeklenemedi, bu yüzden hiçbir şey silinmedi (%v). Diskte yer aç ve tekrar dene ya da \"Hafızayı koru\" seçeneğini kapat.",
		"Your memory could not be saved, so nothing was deleted (%v). Free some disk space and try again, or switch off \"Keep memory\"."), err)}
}

// preserveMemoryDir moves the memory subdirectory out to a new, dated
// ~/memo-memory-backup-… folder, so a subsequent reinstall's fresh data dir
// doesn't destroy it, and returns that folder ("" when there is no memory yet).
// Visible (not dot-prefixed) so the user can find and restore it manually; an
// earlier backup is never touched. When the folder cannot simply be moved (other
// disk) it is copied and checked, and the original stays where it was.
func preserveMemoryDir(dataDir string) (string, error) {
	memoryDir := filepath.Join(dataDir, "memory")
	if _, err := os.Stat(memoryDir); err != nil {
		if os.IsNotExist(err) {
			return "", nil // nothing to preserve
		}
		return "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	base := filepath.Join(home, "memo-memory-backup-"+time.Now().Format("20060102-150405"))
	backupDir := base
	for n := 2; ; n++ {
		if _, err := os.Lstat(backupDir); os.IsNotExist(err) {
			break
		} else if err != nil {
			return "", err
		}
		backupDir = fmt.Sprintf("%s-%d", base, n)
	}
	if err := os.Rename(memoryDir, backupDir); err == nil {
		return backupDir, nil
	}
	if err := copyDirChecked(memoryDir, backupDir); err != nil {
		os.RemoveAll(backupDir) // half a copy, made just now
		return "", err
	}
	return backupDir, nil
}

// copyDirChecked copies a folder and compares the size of every file it wrote.
func copyDirChecked(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o700)
		}
		return copyFileChecked(path, target)
	})
}

func copyFileChecked(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, err := io.Copy(out, in)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.Size() != written {
		return fmt.Errorf("%s: copied %d of %d bytes", filepath.Base(src), written, info.Size())
	}
	return nil
}

// launchWindowsUninstaller best-effort launches the Inno Setup-generated
// uninstaller sitting next to the running exe. Failure is non-fatal — the
// data wipe above already happened, and the user can still uninstall
// manually from Windows Settings if this doesn't fire.
func launchWindowsUninstaller() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	uninstaller := filepath.Join(filepath.Dir(exe), "unins000.exe")
	if _, err := os.Stat(uninstaller); err != nil {
		return
	}
	_ = exec.Command(uninstaller).Start()
}
