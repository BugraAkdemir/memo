// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"memo/internal/config"
	"memo/internal/download"
	"memo/internal/fileutil"
	"memo/internal/logx"
)

// chosenModel is a model for this computer that the person picked before Memo ran
// for the first time, in the setup of the system (first_setup.go). Memo fetches
// the engine and the model by itself and starts it. The file that says so stays
// until that is done, so a computer that is switched off goes on the next time.
type chosenModel struct {
	Repo  string `json:"repo"`
	File  string `json:"file"`
	Bytes int64  `json:"bytes"`
}

func chosenModelPath() string { return config.DataPath("chosen-model.json") }

func readChosenModel() (chosenModel, bool) {
	var m chosenModel
	raw, err := os.ReadFile(chosenModelPath())
	if err != nil {
		return m, false
	}
	if err := json.Unmarshal(raw, &m); err != nil || m.Repo == "" || m.File == "" {
		logx.Printf("chosen model: unusable file %s: %v", chosenModelPath(), err)
		return m, false
	}
	return m, true
}

func (m chosenModel) save() error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return fileutil.AtomicWrite(chosenModelPath(), raw, 0o600)
}

// First and longest pause before another attempt: the network may come up later
// than Memo, or not at all today.
var chosenModelPause, chosenModelPauseMax = 10 * time.Second, 10 * time.Minute

// chosenModelTries ends the attempts that waiting does not help, until the next
// start of Memo: each one fetches the whole engine again.
const chosenModelTries = 3

// bringChosenModel runs in the background from the start of Memo.
func (a *App) bringChosenModel() {
	ctx, failed := a.lifecycle(), 0
	for pause := chosenModelPause; ; pause = min(2*pause, chosenModelPauseMax) {
		m, ok := readChosenModel()
		if !ok {
			return
		}
		err := a.fetchChosenModel(ctx, m)
		if ctx.Err() != nil {
			return
		}
		if err == nil || errors.Is(err, context.Canceled) { // there, or the person stopped it
			_ = os.Remove(chosenModelPath())
			if err == nil {
				a.StartRememberedLocalModel()
			}
			return
		}
		if failed++; failed >= chosenModelTries && !fromNetwork(err) {
			logx.Printf("chosen model: %v; giving up until the next start", err)
			return
		}
		logx.Printf("chosen model: %v; trying again in %s", err, pause)
		select {
		case <-ctx.Done():
			return
		case <-time.After(pause):
		}
	}
}

func fromNetwork(err error) bool {
	var broken *download.NetworkError
	var refused *download.StatusError
	return errors.As(err, &broken) || errors.As(err, &refused)
}

func (a *App) fetchChosenModel(ctx context.Context, m chosenModel) error {
	// The model first: it is the large part, and the engine is quick to follow.
	if !a.hasChatModel(m.File) {
		if err := a.DownloadModel(m.Repo, m.File, m.Bytes); err != nil {
			return err
		}
		if err := a.modelStore.WaitDownload(ctx, m.Repo, m.File); err != nil {
			return err
		}
	}
	if a.CheckLlamaInstallation() {
		return nil
	}
	if err := a.InstallLlamaServer(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if running, err := a.engineInstall.result(); !running {
			return err
		}
	}
}

func (a *App) hasChatModel(file string) bool {
	for _, l := range a.ListLocalModels() {
		if filepath.Base(l.Path) == filepath.Base(file) && l.MissingParts == 0 {
			return true
		}
	}
	return false
}

// chosenModelOnTheWay says, in the language of the interface, how far the model is
// that the person chose in the setup, or what is in its way. "" when none is being
// fetched.
func (a *App) chosenModelOnTheWay() string {
	m, ok := readChosenModel()
	if !ok || a.modelStore == nil {
		return ""
	}
	if running, err := a.engineInstall.result(); !running && err != nil {
		return a.engineInstallError(err).Error()
	}
	for _, p := range a.GetDownloadProgress() {
		if p.RepoID == m.Repo && p.Filename == m.File && p.Error != "" {
			return p.Error
		}
		if p.RepoID == m.Repo && p.Filename == m.File && p.TotalBytes > 0 {
			return fmt.Sprintf(a.t("Seçtiğin model iniyor: %%%d. Bitince Memo kendiliğinden hazır olur.",
				"The model you chose is being downloaded: %d%%. Memo is ready by itself when it is done."), int(p.Percent))
		}
	}
	return a.t("Seçtiğin model hazırlanıyor. Bitince Memo kendiliğinden hazır olur; bunun için internet gerekir.",
		"The model you chose is being prepared. Memo is ready by itself when it is done; this needs the internet.")
}
