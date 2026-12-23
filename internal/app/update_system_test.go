// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"memo/internal/bysystem"
	"memo/internal/updater"
)

func systemFacts() *installFacts {
	f := facts("linux", "amd64", "/usr/lib/memo/memo-backend", nil,
		"/usr/lib/memo/memo-backend", "/usr/lib/memo/run_memo.sh", "/usr/lib/memo/"+bysystem.Marker)
	return &f
}

func TestClassifyInstall_TheSystemComesFirst(t *testing.T) {
	if mode, dir, launcher := classifyInstall(*systemFacts()); mode != updater.ModeSystem || dir != "" || launcher != "" {
		t.Errorf("got (%s, %q, %q)", mode, dir, launcher)
	}
	arm := *systemFacts()
	arm.GOARCH = "arm64" // no published build, but the marker still decides
	if mode, _, _ := classifyInstall(arm); mode != updater.ModeSystem {
		t.Errorf("arm64: %s", mode)
	}
}

func TestCheckForUpdate_TheSystemUpdatesMemo(t *testing.T) {
	cleanOverride(t)
	t.Chdir(t.TempDir())
	t.Setenv("PATH", t.TempDir()) // no engine of the computer either
	t.Setenv("HOME", t.TempDir())
	s := newSite(t)
	s.beacon("V9.9.9", map[string]any{"required_update": true, "components": map[string]string{"llama": "b99999"}})
	a := updApp(t, s, "V5.3.0", systemFacts())

	info, err := a.CheckForUpdate(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if info.Available || info.Required || info.Mode != updater.ModeSystem || info.Latest != "V5.3.0" || info.DownloadURL != "" || info.Error != "" {
		t.Errorf("info = %+v", info)
	}
	if v, err := a.CheckLatestVersion(); v != "" || err != nil {
		t.Errorf("CheckLatestVersion = %q, %v", v, err)
	}
	if n := s.hits.Load(); n != 0 {
		t.Errorf("%d requests left the computer, want none", n)
	}
	if err := a.runAppUpdate(context.Background()); err == nil {
		t.Error("an update was started")
	}
}

func TestCheckForUpdate_EnginesMemoFetchedStayItsJob(t *testing.T) {
	cleanOverride(t)
	engineTree(t, "b9441")
	s := newSite(t)
	s.beacon("V9.9.9", map[string]any{"components": map[string]string{"llama": "b11456"}})
	s.componentManifest("llama", "b11456", "5.3.0", llamaFile("https://data.memocpp.com/x.tar.gz"))
	a := compApp(t, s, "V5.3.0")
	a.update.facts = systemFacts()

	info, _ := a.CheckForUpdate(context.Background(), true)
	if info.Available || info.Latest != "V5.3.0" {
		t.Errorf("Memo itself was offered: %+v", info)
	}
	if c := findComp(info, "llama"); c == nil || !c.Available || c.Latest != "b11456" {
		t.Errorf("llama = %+v", c)
	}
}

func TestTheProgramOfTheSystemIsLeftAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	mine := filepath.Join(home, ".memo", "bin", "memo")
	writeTestFile(t, mine, "x")
	a := &App{}
	a.update.facts = systemFacts()

	_, uninstall := a.UninstallMemo(false)
	for name, err := range map[string]error{"reinstall": a.ReinstallCLI(), "remove": a.RemoveCLI(), "uninstall": uninstall} {
		var worded *WordedError
		if !errors.As(err, &worded) || worded.ErrorCode() != "updated_by_system" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := os.Stat(mine); err != nil {
		t.Errorf("something was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local")); err == nil {
		t.Error("a second memo command was written")
	}
}
