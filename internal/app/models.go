package app

import (
	"errors"
	"memo/internal/config"
	"memo/internal/logx"
	"path/filepath"

	"memo/internal/modelstore"
)

// SearchModels searches HuggingFace for GGUF models matching the query.
func (a *App) SearchModels(query string) ([]modelstore.HFModelResult, error) {
	results, err := a.modelStore.SearchModels(query)
	if err != nil {
		logx.Printf("SearchModels error: %v", err)
		return nil, a.downloadError(err)
	}
	return results, nil
}

// GetModelFiles returns the GGUF files available in a HuggingFace repo.
func (a *App) GetModelFiles(repoID string) ([]modelstore.GGUFFile, error) {
	files, err := a.modelStore.GetModelFiles(repoID)
	if err != nil {
		logx.Printf("GetModelFiles error: %v", err)
		return nil, a.downloadError(err)
	}
	return files, nil
}

// DownloadModel downloads a model file from HuggingFace, or continues a download
// that stopped. expectedSize is only shown until the repository's own figure is
// known.
func (a *App) DownloadModel(repoID, filename string, expectedSize int64) error {
	err := a.modelStore.DownloadModel(repoID, filename, expectedSize)
	if errors.Is(err, modelstore.ErrInFlight) {
		// The setup asks for the memory model while Memo is fetching it: that is what
		// the person wants, and the progress is shown either way.
		err = nil
	}
	if err != nil {
		return a.downloadError(err)
	}
	if modelstore.IsEmbeddingModel(filename, repoID) {
		a.wantMemoryModel()
	}
	// The download itself runs on modelstore's own background goroutine, so
	// this call already returned before it finishes. Watch for it to land
	// and auto-start embedding then if needed — otherwise the common
	// first-run case (backend starts before any model is downloaded, so the
	// Startup()-time auto-start finds nothing) would leave embedding/RAG
	// dead for the rest of the session even after downloading one, until
	// the user finds /embedding.
	goRecover("autoStartEmbeddingAfterDownload", func() { a.autoStartEmbeddingAfterDownload(repoID, filename) })
	return nil
}

// wantMemoryModel records that the person chose to have a memory model, so it is
// started from now on. Skipping it in the setup or stopping it had turned that off.
func (a *App) wantMemoryModel() {
	if a.cfg == nil {
		return
	}
	a.cfgMu.RLock()
	wanted := a.cfg.Memory.EmbeddingAutoStart
	a.cfgMu.RUnlock()
	if wanted {
		return
	}
	if err := a.updateConfig(func(cfg *config.AppConfig) { cfg.Memory.EmbeddingAutoStart = true }); err != nil {
		logx.Printf("MEMORY: could not save the choice of a memory model: %v", err)
	}
}

// autoStartEmbeddingAfterDownload waits for this specific repoID/filename
// download to finish (multiple downloads can run concurrently, so it can't
// just watch "is anything active"), then starts an embedding model
// automatically if memory is enabled and nothing is running yet. Safe to call
// even if the just-downloaded file wasn't an embedding model —
// startupEmbeddingModel checks the configured model, then available local embeddings.
func (a *App) autoStartEmbeddingAfterDownload(repoID, filename string) {
	if err := a.modelStore.WaitDownload(a.lifecycle(), repoID, filename); err != nil {
		return
	}
	if modelstore.IsEmbeddingModel(filename, repoID) {
		// Again: leaving the setup while its store window is still downloading one
		// looks like "no memory model" to the setup.
		a.wantMemoryModel()
	}
	if !a.GetMemoryEnabled() || a.llamaEmbedServer == nil || a.llamaEmbedServer.IsRunning() {
		return
	}
	a.autoStartEmbeddingModel()
}

// GetDownloadProgress returns every currently tracked download or import, the
// reason of a failed one in the language of the interface.
func (a *App) GetDownloadProgress() []*modelstore.DownloadProgress {
	list := a.modelStore.GetDownloadProgress()
	for _, p := range list {
		if p.Err != nil {
			p.Error = a.downloadError(p.Err).Error()
		}
	}
	return list
}

// CancelDownload cancels an in-progress model download, or dismisses an
// errored one, identified by repoID/filename. What had arrived is deleted.
func (a *App) CancelDownload(repoID, filename string) {
	a.modelStore.CancelDownload(repoID, filename)
}

// ImportLocalModel adds a GGUF file of this computer to the models directory. A
// copy that takes time goes on in the background and is listed like a download.
func (a *App) ImportLocalModel(sourcePath string) error {
	name, err := a.modelStore.ImportLocalModel(sourcePath)
	if err != nil {
		return a.downloadError(err)
	}
	if modelstore.IsEmbeddingModel(filepath.Base(sourcePath), "") {
		a.wantMemoryModel()
	}
	goRecover("autoStartEmbeddingAfterImport", func() { a.autoStartEmbeddingAfterDownload("", name) })
	return nil
}

// ListLocalModels returns all locally available models.
func (a *App) ListLocalModels() []modelstore.LocalModel {
	local := a.modelStore.ListLocalModels()
	if a.cfg == nil {
		return local
	}
	a.cfgMu.RLock()
	defer a.cfgMu.RUnlock()
	for i := range local {
		local[i].CtxSize = contextSettingFor(a.cfg.Llama, local[i].Path)
	}
	return local
}

// DeleteLocalModel removes a local model file.
func (a *App) DeleteLocalModel(path string) error {
	return a.modelStore.DeleteLocalModel(path)
}
