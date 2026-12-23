// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/models"
)

// newVoiceApp is an App with a stand-in for whisper-server (any program that
// takes --port and answers there) and a small speech model on a fake hub.
func newVoiceApp(t *testing.T, hub *fakeHub) *App {
	t.Helper()
	a, _ := newLocalModelApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	a.cfg.Whisper.Port = ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	a.cfg.Whisper.BinaryPath = a.cfg.Llama.BinaryPath
	t.Cleanup(a.stopSTTServer)

	old := voiceModel
	sum := sha256.Sum256([]byte(hub.content))
	voiceModel = download.Options{
		URL: "https://hub.invalid/" + voiceModelFile, Size: int64(len(hub.content)), SHA256: hex.EncodeToString(sum[:]),
		Transport: hub, Backoff: time.Millisecond,
	}
	t.Cleanup(func() { voiceModel = old })
	return a
}

// Switching voice input on used to report success and then fail on every
// recording when the speech model was not there.
func TestVoiceInput_TheFirstTimeFetchesTheModel(t *testing.T) {
	hub := &fakeHub{content: "speech model", hold: make(chan struct{})}
	a := newVoiceApp(t, hub)
	if st := a.VoiceInputStatus(); st.State != models.VoiceOff || st.ToDownload != int64(len(hub.content)) {
		t.Fatalf("status before: %+v", st)
	}
	for range 2 { // pressing twice is one download
		if err := a.SetWhisperEnabled(true); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "the download", func() bool { return hub.asked.Load() > 0 })
	if st := a.VoiceInputStatus(); st.State != models.VoiceDownloading || st.Enabled || st.Total != int64(len(hub.content)) {
		t.Fatalf("status while downloading: %+v", st)
	}
	close(hub.hold)
	waitFor(t, "voice input", func() bool { return a.VoiceInputStatus().State == models.VoiceReady })
	if !a.GetWhisperEnabled() || hub.asked.Load() != 1 {
		t.Fatalf("enabled = %v after %d requests", a.GetWhisperEnabled(), hub.asked.Load())
	}
	if err := a.SetWhisperEnabled(false); err != nil {
		t.Fatal(err)
	}
	if st := a.VoiceInputStatus(); st.State != models.VoiceOff || st.Enabled || st.ToDownload != 0 {
		t.Fatalf("status after switching off: %+v", st)
	}
}

func TestVoiceInput_SwitchingOffStopsTheDownload(t *testing.T) {
	hub := &fakeHub{content: "speech model", hold: make(chan struct{})}
	a := newVoiceApp(t, hub)
	if err := a.SetWhisperEnabled(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the download", func() bool { return hub.asked.Load() > 0 })
	if err := a.SetWhisperEnabled(false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the end of the download", func() bool { return a.VoiceInputStatus().State == models.VoiceOff })
	if a.GetWhisperEnabled() {
		t.Fatal("voice input is on although it was switched off")
	}
	if left, _ := os.ReadDir(config.DataPath("models")); len(left) != 0 {
		t.Fatalf("left on disk: %v", left)
	}
}

func TestVoiceInput_SaysWhenThereIsNoEngine(t *testing.T) {
	a := newVoiceApp(t, &fakeHub{content: "speech model"})
	t.Setenv("PATH", t.TempDir())
	a.cfg.Whisper.BinaryPath = filepath.Join(t.TempDir(), "none")
	var worded *WordedError
	if err := a.SetWhisperEnabled(true); !errors.As(err, &worded) || worded.ErrorCode() != "voice_engine_missing" {
		t.Fatalf("got %v", err)
	}
	if a.GetWhisperEnabled() || a.VoiceInputStatus().State != models.VoiceEngineMissing {
		t.Fatalf("status: %+v", a.VoiceInputStatus())
	}
}

func TestVoiceInput_StaysOffWhenTheEngineDoesNotStart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("relies on a file without the execute permission")
	}
	a := newVoiceApp(t, &fakeHub{content: "speech model"})
	broken := filepath.Join(t.TempDir(), "whisper-server")
	if err := os.WriteFile(broken, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.cfg.Whisper.BinaryPath = broken
	model := config.DataPath("models", voiceModelFile)
	if err := os.MkdirAll(filepath.Dir(model), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("speech model"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.SetWhisperEnabled(true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the failure", func() bool { return a.VoiceInputStatus().State == models.VoiceFailed })
	waitFor(t, "the switch to go back", func() bool { return !a.GetWhisperEnabled() })
	if st := a.VoiceInputStatus(); st.Error == "" {
		t.Fatalf("no reason: %+v", st)
	}
}
