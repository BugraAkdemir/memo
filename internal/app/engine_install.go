// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"memo/internal/bysystem"
	"memo/internal/components"
	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/llama"
	"memo/internal/logx"
	"memo/internal/updater"
)

// Installing or repairing the engine that runs local models.
//
// The first choice is Memo's own signed engine package, the one the engine updates
// use: it lands in <data>/components, is found by itself and keeps being updated.
// Only where there is none for this computer, llama.cpp's own package is fetched
// (llama.Installer) and its path saved.

// engineInstallState is what App knows about a running or failed installation.
type engineInstallState struct {
	mu     sync.Mutex
	status llama.InstallStatus
	err    error // why the last one failed; status holds the words for it
}

// result says whether an installation is running, and why the last one failed.
func (s *engineInstallState) result() (running bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status.Running, s.err
}

func (a *App) engineProgress(step string, percent int) {
	a.engineInstall.mu.Lock()
	defer a.engineInstall.mu.Unlock()
	a.engineInstall.status.Step, a.engineInstall.status.Percent = step, percent
}

// LlamaInstallStatus reports how far the installation started by
// InstallLlamaServer is, and why the last one failed.
func (a *App) LlamaInstallStatus() llama.InstallStatus {
	a.engineInstall.mu.Lock()
	defer a.engineInstall.mu.Unlock()
	return a.engineInstall.status
}

// InstallLlamaServer installs or repairs the engine in the background and returns
// at once; LlamaInstallStatus tells how it goes. A running installation is joined.
func (a *App) InstallLlamaServer() error {
	a.engineInstall.mu.Lock()
	if a.engineInstall.status.Running {
		a.engineInstall.mu.Unlock()
		return nil
	}
	a.engineInstall.status = llama.InstallStatus{Running: true, Step: llama.InstallDownloading}
	a.engineInstall.mu.Unlock()

	goRecover("installEngine", func() {
		err := errors.New("stopped unexpectedly")
		defer func() {
			status := llama.InstallStatus{}
			if err != nil {
				logx.Printf("INSTALL: failed: %v", err)
				status.Error = a.engineInstallError(err).Error()
			}
			a.engineInstall.mu.Lock()
			a.engineInstall.status, a.engineInstall.err = status, err
			a.engineInstall.mu.Unlock()
		}()
		err = a.installEngine(a.lifecycle())
	})
	return nil
}

func (a *App) installEngine(ctx context.Context) error {
	a.swarmMu.Lock()
	swarm := a.swarmServer
	a.swarmMu.Unlock()
	if swarm != nil && swarm.IsRunning() {
		return &WordedError{code: "engine_in_use", cause: errors.New("swarm is running"), text: a.t(
			"Memo Swarm şu an motoru kullanıyor. Önce onu durdur.",
			"Memo Swarm is using the engine right now. Stop it first.")}
	}
	// One at a time with the engine updates: both replace the same folder.
	a.update.mu.Lock()
	if a.update.running {
		a.update.mu.Unlock()
		return updater.ErrBusy
	}
	a.update.running = true
	a.update.mu.Unlock()
	defer func() {
		a.update.mu.Lock()
		a.update.running = false
		a.update.mu.Unlock()
		a.invalidateUpdateInfo()
	}()
	_ = os.Remove(config.DataPath(".force_cpu"))

	// Memo's own package carries engines for every kind of graphics card and the
	// model for speech, several hundred megabytes. A Memo that came with the system
	// takes llama.cpp's small one for this computer.
	if !bysystem.Installed() {
		err := a.installOwnEngine(ctx)
		if err == nil || ctx.Err() != nil {
			return err
		}
		logx.Printf("INSTALL: Memo's own engine package: %v; trying the one of llama.cpp", err)
	}

	var resume func() error
	installer := *a.llamaInstaller
	installer.Progress = a.engineProgress
	installer.BeforeReplace = func() (err error) {
		resume, err = a.quiesceLlama()
		return err
	}
	path, err := installer.Install(ctx, func(line string) { logx.Info("INSTALL:", line) })
	if err == nil {
		err = a.updateConfig(func(cfg *config.AppConfig) {
			cfg.Llama.BinaryPath, cfg.Llama.BinaryPathBy = path, a.GetVersion()
		})
	}
	if resume != nil {
		if rerr := resume(); err == nil {
			err = rerr
		}
	}
	return err
}

// installOwnEngine installs the signed package of the newest engine release.
func (a *App) installOwnEngine(ctx context.Context) error {
	client := a.updateClient()
	beacon, err := client.FetchBeacon(ctx)
	if err != nil {
		return err
	}
	version, ok := beacon.Components[string(components.Llama)]
	if !ok {
		return errors.New("no engine release is announced")
	}
	manifest, err := client.ComponentManifest(ctx, string(components.Llama), version)
	if err != nil {
		return err
	}
	if manifest.RequiresApp != "" {
		mine, merr := updater.ParseVersion(a.GetVersion())
		need, nerr := updater.ParseVersion(manifest.RequiresApp)
		if merr == nil && nerr == nil && mine.Compare(need) < 0 {
			return fmt.Errorf("engine %s needs Memo %s", version, manifest.RequiresApp)
		}
	}
	folder, pkg, ok := enginePackageFor(manifest.Files, runtime.GOOS, runtime.GOARCH, a.engineFolder(components.Llama), a.DetectGPU().Type)
	if !ok {
		return fmt.Errorf("engine %s has no package for %s/%s", version, runtime.GOOS, runtime.GOARCH)
	}

	// Cleared first, so a model that is started again after the change runs on the
	// new engine; put back when that fails.
	a.cfgMu.RLock()
	path, by := a.cfg.Llama.BinaryPath, a.cfg.Llama.BinaryPathBy
	a.cfgMu.RUnlock()
	setPath := func(path, by string) error {
		return a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.BinaryPath, cfg.Llama.BinaryPathBy = path, by })
	}
	if err := setPath("", ""); err != nil {
		return err
	}
	inst := updater.ComponentInstall{
		OverrideRoot: components.OverrideRoot(config.DataDir()),
		OS:           runtime.GOOS,
		Folder:       folder,
		Component:    components.Llama,
		Version:      version,
		File:         pkg,
		HTTP:         client.HTTP,
		OnProgress: func(p updater.Progress) {
			if p.Total > 0 {
				a.engineProgress(llama.InstallDownloading, int(min(p.Done*100/p.Total, 99)))
			}
		},
		Quiesce: func() (func() error, error) {
			a.engineProgress(llama.InstallUnpacking, 0)
			return a.quiesceLlama()
		},
	}
	inst.Verify = func() error { return a.verifyEngine(components.Llama, inst.Dest(), version) }
	if err := updater.InstallComponent(ctx, inst); err != nil {
		if serr := setPath(path, by); serr != nil {
			logx.Printf("INSTALL: could not restore the engine path: %v", serr)
		}
		return err
	}
	logx.Printf("INSTALL: engine %s installed in %s", version, inst.Dest())
	return nil
}

// enginePackageFor picks the package and the engine folder it goes into: the
// folder in use, the one for the graphics card, or the general one, which runs
// everywhere. ARM packages have their own names but go into the same folders.
func enginePackageFor(files map[string]updater.File, goos, goarch, inUse string, gpu llama.GPUType) (folder string, pkg updater.File, ok bool) {
	folders := []string{inUse}
	if gpu == llama.GPUTypeNVIDIA {
		folders = append(folders, "nvidia")
	}
	folders = append(folders, "cpu")
	for _, folder := range folders {
		if folder == "" {
			continue
		}
		if pkg, ok := files[packageKey(goos, goarch, folder)]; ok {
			return folder, pkg, true
		}
	}
	return "", updater.File{}, false
}

// packageKey names the package of an engine folder in a component manifest.
func packageKey(goos, goarch, folder string) string {
	key := goos + "/" + folder
	if goos == "linux" && goarch == "arm64" && !strings.HasSuffix(key, "-arm64") {
		key += "-arm64"
	}
	return key
}

// dropFallbackEngine goes back to Memo's own engine after an update of Memo: a
// path that an earlier version saved by itself would keep the old engine in use
// for ever.
func (a *App) dropFallbackEngine() {
	a.cfgMu.RLock()
	path, by, mode := a.cfg.Llama.BinaryPath, a.cfg.Llama.BinaryPathBy, a.cfg.Llama.EngineMode
	a.cfgMu.RUnlock()
	// Before 5.3 nothing recorded who set the path, but only Memo uses this folder.
	own := by != "" || filepath.Dir(path) == config.DataPath("bin")
	if path == "" || !own || by == a.GetVersion() || llama.EngineFlavor("", mode) == "" {
		return
	}
	logx.Printf("engine: using Memo's own engine again instead of %s", path)
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Llama.BinaryPath, cfg.Llama.BinaryPathBy = "", "" }); err != nil {
		logx.Printf("engine: could not save that: %v", err)
	}
}

// engineInstallError words a failed installation for the person.
func (a *App) engineInstallError(err error) error {
	var known *WordedError
	if errors.As(err, &known) {
		return known
	}
	var space *download.SpaceError
	var network *download.NetworkError
	code, text := "engine_install_failed", a.t(
		"Motor kurulamadı. Memo'yu memocpp.com'dan yeniden kurmak da motoru geri getirir; o zamana kadar bir API anahtarı ya da abonelik kullanabilirsin.",
		"The engine could not be installed. Installing Memo again from memocpp.com brings it back too; until then you can use an API key or a subscription.")
	if bysystem.Installed() {
		text = a.t(
			"Yapay zekâ motoru kurulamadı. Memo bunu bir sonraki açılışta yeniden dener; o zamana kadar ücretsiz modelleri ya da kendi anahtarını kullanabilirsin.",
			"The AI engine could not be installed. Memo tries again the next time it starts; until then you can use the free models or your own key.")
	}
	switch {
	case errors.Is(err, updater.ErrBusy):
		code, text = "engine_update_running", a.t(
			"Şu an bir güncelleme kuruluyor. Bitince tekrar dene.",
			"An update is being installed right now. Try again when it is done.")
	case errors.As(err, &space):
		code, text = a.downloadErrorText(err)
	case errors.Is(err, updater.ErrNoSpace):
		code, text = "disk_full", a.t("Diskte yeterli yer yok.", "There is not enough space on the disk.")
	case errors.As(err, &network):
		code, text = "engine_download_offline", a.t(
			"Motor indirilemedi: bağlantı koptu ya da internete ulaşılamıyor. Bağlantını kontrol edip tekrar dene; indirme kaldığı yerden devam eder.",
			"The engine could not be downloaded: the connection broke off or there is no internet. Check it and try again; the download continues where it stopped.")
	}
	return &WordedError{code: code, cause: err, text: strings.TrimSpace(text)}
}
