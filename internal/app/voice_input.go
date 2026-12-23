// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/logx"
	"memo/internal/models"
	"memo/internal/whisper"
)

// Voice input on this computer: whisper-server and its speech model. The engine
// comes with Memo where it exists; the model (488 MB) is downloaded the first time
// somebody switches voice input on, unless an installed copy already has it. Voice
// input counts as on only when it can really work.

// voiceModel is the speech model, as ggerganov/whisper.cpp publishes it on Hugging
// Face.
var voiceModel = download.Options{
	URL:    "https://huggingface.co/ggerganov/whisper.cpp/resolve/main/ggml-small.bin",
	Size:   487601967,
	SHA256: "1be3a9b2063867b937e64e2ec7483364a79917e157fa98c5d94b5c1fffea987b",
}

const voiceModelFile = "ggml-small.bin"

// voiceInputState is what App knows about voice input that is not on yet.
type voiceInputState struct {
	run sync.Mutex // held while whisper-server is started

	mu     sync.Mutex // guards the fields below
	busy   string     // models.VoiceDownloading, models.VoiceStarting or ""
	cancel context.CancelFunc
	done   int64
	failed error
}

func (s *voiceInputState) set(busy string, failed error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy, s.failed = busy, failed
}

func (a *App) whisperConfig() config.WhisperConfig {
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	return a.cfg.Whisper
}

// VoiceInputStatus reports what voice input on this computer is doing.
func (a *App) VoiceInputStatus() models.VoiceInputStatus {
	cfg := a.whisperConfig()
	st := models.VoiceInputStatus{State: models.VoiceOff, Enabled: cfg.Enabled}

	a.voiceInput.mu.Lock()
	busy, failed, done := a.voiceInput.busy, a.voiceInput.failed, a.voiceInput.done
	a.voiceInput.mu.Unlock()
	if busy != "" {
		st.State = busy
		if busy == models.VoiceDownloading {
			st.Done, st.Total = done, voiceModel.Size
			st.Percent = min(float64(done)/float64(voiceModel.Size)*100, 99)
		}
		return st
	}
	if _, err := whisper.FindBinary(cfg.BinaryPath); err != nil {
		st.State = models.VoiceEngineMissing
		return st
	}
	if whisper.FindModel(cfg.ModelPath) == "" {
		st.ToDownload = voiceModel.Size - download.PartialSize(config.DataPath("models", voiceModelFile))
	}
	a.whisperMu.RLock()
	ws := a.whisperServer
	a.whisperMu.RUnlock()
	switch {
	case ws != nil && ws.IsRunning():
		st.State = models.VoiceReady
	case ws != nil:
		// It closed by itself; whisper.Server tries a few times to start it again.
		st.State, st.Error = models.VoiceFailed, a.t(
			"Ses tanıma motoru kapandı. Birazdan geri gelmezse sesli komutu kapatıp aç.",
			"The speech engine has closed. If it does not come back in a moment, switch voice input off and on again.")
	case failed != nil:
		st.State, st.Error = models.VoiceFailed, failed.Error()
	}
	return st
}

// GetWhisperEnabled reports whether speech-to-text is enabled.
func (a *App) GetWhisperEnabled() bool {
	return a.whisperConfig().Enabled
}

// SetWhisperEnabled turns speech-to-text on or off. Its ~500MB model sits idle in
// RAM once started, so this starts and stops the process.
//
// Turning it on for the first time downloads the model: the call returns at once,
// and voice input turns itself on when that is done (see VoiceInputStatus). It
// stays off when it cannot work.
func (a *App) SetWhisperEnabled(enabled bool) error {
	if !enabled {
		a.voiceInput.mu.Lock()
		cancel := a.voiceInput.cancel
		a.voiceInput.failed = nil
		a.voiceInput.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		if err := a.saveWhisperEnabled(false); err != nil {
			return err
		}
		a.stopSTTServer()
		return nil
	}

	cfg := a.whisperConfig()
	if _, err := whisper.FindBinary(cfg.BinaryPath); err != nil {
		return &WordedError{code: "voice_engine_missing", cause: err, text: a.t(
			"Bu bilgisayar için ses tanıma motoru yok. Onun yerine Ayarlar › Sesli Mod'dan bir konuşma tanıma sağlayıcısı ekleyebilirsin.",
			"There is no speech engine for this computer. You can add a speech-to-text provider in Settings › Live Mode instead.")}
	}
	if whisper.FindModel(cfg.ModelPath) == "" {
		return a.downloadVoiceModel(false)
	}
	if err := a.saveWhisperEnabled(true); err != nil {
		return err
	}
	a.voiceInput.set(models.VoiceStarting, nil)
	goRecover("startSTTServer", func() { a.turnOnVoiceInput() })
	return nil
}

func (a *App) saveWhisperEnabled(on bool) error {
	return a.updateConfig(func(cfg *config.AppConfig) { cfg.Whisper.Enabled = on })
}

// turnOnVoiceInput starts the engine after the person switched it on, and takes
// the switch back when it does not come up.
func (a *App) turnOnVoiceInput() {
	if err := a.startWhisper(); err != nil {
		logx.Printf("STT: voice input stays off: %v", err)
		if err := a.saveWhisperEnabled(false); err != nil {
			logx.Printf("STT: could not save that: %v", err)
		}
	}
}

// startSTTServer brings voice input up at launch, and again after an engine
// update. An installation whose model is gone (an update that no longer carries
// it) fetches it: the person has voice input on.
func (a *App) startSTTServer() {
	cfg := a.whisperConfig()
	if !cfg.Enabled {
		logx.Info("STT: disabled by config")
		return
	}
	if _, err := whisper.FindBinary(cfg.BinaryPath); err == nil && whisper.FindModel(cfg.ModelPath) == "" {
		if err := a.downloadVoiceModel(true); err != nil {
			logx.Printf("STT: %v", err)
		}
		return
	}
	if err := a.startWhisper(); err != nil {
		logx.Printf("STT: whisper server start failed: %v", err)
	}
}

// startWhisper starts whisper-server and waits until it answers. The error is a
// sentence for the person and is kept for VoiceInputStatus.
func (a *App) startWhisper() (err error) {
	a.voiceInput.run.Lock()
	defer a.voiceInput.run.Unlock()
	a.voiceInput.set(models.VoiceStarting, nil)
	defer func() { a.voiceInput.set("", err) }()

	a.whisperMu.RLock()
	running := a.whisperServer != nil && a.whisperServer.IsRunning()
	a.whisperMu.RUnlock()
	cfg := a.whisperConfig()
	if running || !cfg.Enabled {
		return nil
	}
	port := cfg.Port
	if port <= 0 {
		port = 9877
	}
	lang := cfg.Language
	if lang == "" {
		lang = "auto"
	}

	ws := whisper.NewServer(port)
	err = ws.Start(cfg.BinaryPath, cfg.ModelPath, lang, port)
	if err == nil {
		err = ws.WaitReady(30 * time.Second)
	}
	if err != nil {
		_ = ws.Stop()
		return &WordedError{code: "voice_start_failed", cause: err, text: a.t(
			"Ses tanıma motoru başlatılamadı. Bilgisayarı yeniden başlatıp tekrar dene; sürerse Ayarlar › Sesli Mod'dan bir sağlayıcı ekle.",
			"The speech engine could not be started. Restart the computer and try again; if it keeps happening, add a provider in Settings › Live Mode.")}
	}

	a.whisperMu.Lock()
	a.whisperServer = ws
	a.whisperMu.Unlock()
	if !a.GetWhisperEnabled() {
		a.stopSTTServer() // switched off while it was starting
		return nil
	}
	logx.Printf("STT: whisper server ready on :%d", port)
	return nil
}

func (a *App) stopSTTServer() {
	a.whisperMu.Lock()
	ws := a.whisperServer
	a.whisperServer = nil
	a.whisperMu.Unlock()
	if ws != nil {
		_ = ws.Stop()
	}
}

// downloadVoiceModel fetches the speech model in the background and then starts
// voice input. wasOn says that voice input is switched on already; otherwise it is
// switched on when the model is there. A download that runs already is joined.
func (a *App) downloadVoiceModel(wasOn bool) error {
	dest := config.DataPath("models", voiceModelFile)
	a.voiceInput.mu.Lock()
	if a.voiceInput.busy != "" {
		a.voiceInput.mu.Unlock()
		return nil
	}
	ctx, cancel := context.WithCancel(a.lifecycle())
	a.voiceInput.busy, a.voiceInput.failed = models.VoiceDownloading, nil
	a.voiceInput.cancel, a.voiceInput.done = cancel, download.PartialSize(dest)
	a.voiceInput.mu.Unlock()

	goRecover("downloadVoiceModel", func() {
		defer cancel()
		err := errors.New("stopped unexpectedly")
		defer func() {
			a.voiceInput.mu.Lock()
			a.voiceInput.cancel = nil
			a.voiceInput.mu.Unlock()
			a.voiceModelArrived(ctx, dest, wasOn, err)
		}()
		logx.Printf("STT: downloading the speech model to %s", dest)
		o := voiceModel
		o.Dest = dest
		o.OnProgress = func(done, _ int64) {
			a.voiceInput.mu.Lock()
			a.voiceInput.done = done
			a.voiceInput.mu.Unlock()
		}
		err = download.Fetch(ctx, o)
	})
	return nil
}

func (a *App) voiceModelArrived(ctx context.Context, dest string, wasOn bool, err error) {
	if ctx.Err() != nil {
		if err != nil && a.lifecycle().Err() == nil {
			download.RemovePartial(dest) // switched off: what arrived is not wanted
		}
		a.voiceInput.set("", nil)
		return
	}
	if err != nil {
		logx.Printf("STT: speech model: %v", err)
		_, reason := a.downloadErrorText(err)
		a.voiceInput.set("", &WordedError{code: "voice_download_failed", cause: err, text: fmt.Sprintf(
			a.t("Ses modeli indirilemedi. %s", "The speech model could not be downloaded. %s"), reason)})
		return
	}
	if fi, statErr := os.Stat(dest); statErr == nil {
		logx.Printf("STT: speech model ready (%d MB)", fi.Size()>>20)
	}
	a.voiceInput.set(models.VoiceStarting, nil)
	if wasOn {
		a.startSTTServer()
		return
	}
	if err := a.saveWhisperEnabled(true); err != nil {
		a.voiceInput.set("", err)
		return
	}
	a.turnOnVoiceInput()
}
