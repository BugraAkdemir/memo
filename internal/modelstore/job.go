package modelstore

import (
	"context"
	"errors"
	"fmt"
	"memo/internal/download"
	"memo/internal/gguf"
	"memo/internal/logx"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A download is a job: the model, all of its parts and its vision add-on
// (projector) are one row with one progress and one cancel button. What a job
// has fetched stays on disk when it fails, so starting it again continues it.

var (
	// ErrInFlight means this download already runs.
	ErrInFlight = errors.New("modelstore: already downloading")
	// ErrInterrupted is the state of a download that Memo was closed in the middle
	// of. Starting it again continues it.
	ErrInterrupted = errors.New("modelstore: download was interrupted")
	// ErrMissingParts means files of a model in several parts are missing.
	ErrMissingParts = errors.New("modelstore: parts of the model are missing")

	errStopped = errors.New("modelstore: download stopped unexpectedly")
)

// partialMaxAge is how long an unfinished download nobody continues is kept.
const partialMaxAge = 7 * 24 * time.Hour

// jobFile is one file of a download.
type jobFile struct {
	item hfTreeItem // as the repository lists it; no Size when it does not
	dest string
}

func (f jobFile) sha256() string {
	if f.item.LFS == nil {
		return ""
	}
	return f.item.LFS.OID
}

// restoreInterrupted lists the downloads an earlier run did not finish as failed
// ones, so the person sees them and can continue or remove them. Older leftovers
// and those that cannot be continued are deleted. Only New calls it: no download
// can be writing yet.
func (s *Store) restoreInterrupted() {
	for _, p := range download.Partials(s.modelsDir, partialMaxAge) {
		repoID, filename := p.Tag["repo"], p.Tag["file"]
		if repoID == "" || !validRepoFile(filename) {
			continue // somebody else's, like the voice model
		}
		key := downloadKey(repoID, filename)
		if _, ok := s.downloads[key]; ok {
			continue
		}
		before, _ := strconv.ParseInt(p.Tag["before"], 10, 64)
		total, _ := strconv.ParseInt(p.Tag["total"], 10, 64)
		entry := s.addLocked(key, &DownloadProgress{RepoID: repoID, Filename: filename, TotalBytes: total, Downloaded: before + p.Have}, nil)
		if total > 0 {
			entry.progress.Percent = min(float64(entry.progress.Downloaded)/float64(total)*100, 99)
		}
		if rel := filepath.FromSlash(p.Tag["model"]); filepath.IsLocal(rel) {
			entry.modelPath = filepath.Join(s.modelsDir, rel)
		}
		entry.progress.Err, entry.progress.Error = ErrInterrupted, ErrInterrupted.Error()
		entry.result = ErrInterrupted
		close(entry.done)
	}
}

// addLocked registers a job in place of an earlier one with the same key. The
// caller holds s.mu.
func (s *Store) addLocked(key string, p *DownloadProgress, cancel context.CancelFunc) *downloadEntry {
	if s.downloads == nil {
		s.downloads = make(map[string]*downloadEntry)
	}
	if _, ok := s.downloads[key]; !ok {
		s.order = append(s.order, key)
	}
	p.Active = true
	entry := &downloadEntry{progress: p, cancelFn: cancel, done: make(chan struct{})}
	s.downloads[key] = entry
	return entry
}

// removeLocked drops entry from the list unless another job took its place.
func (s *Store) removeLocked(key string, entry *downloadEntry) {
	if s.downloads[key] != entry {
		return
	}
	delete(s.downloads, key)
	if i := slices.Index(s.order, key); i >= 0 {
		s.order = slices.Delete(s.order, i, i+1)
	}
}

// start runs work as a job in the background. It fails with ErrInFlight when the
// same job already runs; a failed one is replaced.
func (s *Store) start(p *DownloadProgress, work func(context.Context, *downloadEntry) error) error {
	key := downloadKey(p.RepoID, p.Filename)
	ctx, cancel := context.WithCancel(context.Background())
	s.mu.Lock()
	if running := s.downloads[key]; running != nil && running.cancelFn != nil {
		s.mu.Unlock()
		cancel()
		return fmt.Errorf("%w: %s", ErrInFlight, p.Filename)
	}
	entry := s.addLocked(key, p, cancel)
	s.mu.Unlock()

	go func() {
		defer logx.Recover("modelstore.Store job: " + key)
		defer cancel()
		err := errStopped // what a panic below leaves behind
		defer func() { s.finish(ctx, key, entry, err) }()
		err = work(ctx, entry)
	}()
	return nil
}

func (s *Store) finish(ctx context.Context, key string, entry *downloadEntry, err error) {
	cancelled := err != nil && ctx.Err() != nil
	if cancelled {
		err = context.Canceled
		s.discard(entry)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.cancelFn = nil
	entry.result = err
	switch {
	case cancelled:
		s.removeLocked(key, entry)
		logx.Printf("modelstore: %s cancelled", key)
	case err != nil:
		entry.progress.Err, entry.progress.Error, entry.progress.Speed = err, err.Error(), ""
		logx.Printf("modelstore: %s failed: %v", key, err)
	default:
		entry.progress.Active = false
		entry.progress.Percent = 100
		logx.Printf("modelstore: %s complete", key)
		// Drop the entry a little after it finishes so the UI gets a beat to show
		// "100%" before the download disappears from lists.
		time.AfterFunc(3*time.Second, func() {
			defer logx.Recover("modelstore.Store download cleanup")
			s.mu.Lock()
			defer s.mu.Unlock()
			s.removeLocked(key, entry)
		})
	}
	close(entry.done)
}

// discard deletes what a job that the person gave up left on disk. Finished
// models stay, and so do files that were there before the job.
func (s *Store) discard(entry *downloadEntry) {
	s.mu.RLock()
	modelPath, fetched := entry.modelPath, entry.fetched
	s.mu.RUnlock()
	if modelPath == "" {
		return
	}
	parts := gguf.Parts(modelPath)
	complete := true
	for _, part := range parts {
		download.RemovePartial(part)
		if _, err := os.Stat(part); err != nil {
			complete = false
		}
	}
	projectors := modelPath + ".mmproj"
	download.RemovePartial(filepath.Join(projectors, "mmproj.gguf"))
	if complete {
		_ = os.Remove(projectors) // only when it is empty
		return
	}
	for _, f := range fetched {
		_ = os.Remove(f)
	}
	if _, err := os.Stat(parts[0]); os.IsNotExist(err) {
		_ = os.RemoveAll(projectors) // belongs to this model alone
	}
	for dir := filepath.Dir(modelPath); dir != filepath.Clean(s.modelsDir) && len(dir) > len(s.modelsDir); dir = filepath.Dir(dir) {
		if os.Remove(dir) != nil {
			break // not empty
		}
	}
}

// CancelDownload stops the download for repoID/filename if it's running, and
// dismisses it if it failed. Either way what it left behind is deleted.
func (s *Store) CancelDownload(repoID, filename string) {
	key := downloadKey(repoID, gguf.Parts(filename)[0])
	s.mu.RLock()
	entry := s.downloads[key]
	var cancel context.CancelFunc
	if entry != nil {
		cancel = entry.cancelFn
	}
	s.mu.RUnlock()
	if entry == nil {
		return
	}
	if cancel != nil {
		cancel() // the worker cleans up and removes the entry
		return
	}
	if entry.failed() {
		s.discard(entry)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removeLocked(key, entry)
}

// failed reports whether an ended job ended badly.
func (e *downloadEntry) failed() bool {
	select {
	case <-e.done:
		return e.result != nil
	default:
		return false
	}
}

// WaitDownload blocks until the job for repoID/filename has ended and returns its
// error: nil when it is complete or not known, context.Canceled when the person
// cancelled it. It returns ctx.Err() when ctx ends first; the job goes on then.
func (s *Store) WaitDownload(ctx context.Context, repoID, filename string) error {
	s.mu.RLock()
	entry := s.downloads[downloadKey(repoID, gguf.Parts(filename)[0])]
	s.mu.RUnlock()
	if entry == nil {
		return nil
	}
	select {
	case <-entry.done:
		return entry.result
	case <-ctx.Done():
		return ctx.Err()
	}
}

// unfinishedPaths are the models that a running or failed job is responsible for.
func (s *Store) unfinishedPaths() map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	paths := map[string]bool{}
	for _, entry := range s.downloads {
		if entry.modelPath != "" {
			paths[entry.modelPath] = true
		}
	}
	return paths
}

// ─── Download ────────────────────────────────────────────────────

// DownloadModel starts downloading repoID/filename in the background, with all of
// its parts and its vision add-on, or continues a download that failed. Multiple
// downloads can run concurrently as long as they're for different repo+file
// pairs, so e.g. a chat model and a memory model can download at once.
// expectedSize is only shown until the repository has told the real one.
func (s *Store) DownloadModel(repoID, filename string, expectedSize int64) error {
	if !validRepoFile(filename) {
		return fmt.Errorf("modelstore.Download: invalid model filename")
	}
	filename = gguf.Parts(filename)[0]
	return s.start(&DownloadProgress{RepoID: repoID, Filename: filename, TotalBytes: expectedSize},
		func(ctx context.Context, entry *downloadEntry) error {
			return s.downloadWithProjector(ctx, entry, repoID, filename, expectedSize)
		})
}

// doDownload fetches one file of a repository into the models folder. The list of
// the repository's files is only needed to check the result.
func (s *Store) doDownload(ctx context.Context, entry *downloadEntry, repoID, filename string, expectedSize int64) error {
	item := hfTreeItem{Path: filename}
	if tree, err := s.modelTree(ctx, repoID); err != nil {
		logx.Printf("modelstore: could not fetch expected checksum for %s/%s, skipping integrity verification: %v", repoID, filename, err)
	} else if found, ok := treeItem(tree, filename); ok {
		item = found
	}
	dest := filepath.Join(s.modelsDir, filepath.FromSlash(filename))
	return s.fetchJob(ctx, entry, repoID, filename, dest, []jobFile{{item: item, dest: dest}}, expectedSize)
}

func treeItem(tree []hfTreeItem, name string) (hfTreeItem, bool) {
	for _, f := range tree {
		if f.Path == name {
			return f, true
		}
	}
	return hfTreeItem{Path: name}, false
}

func fileURL(repoID, name string) string {
	segments := strings.Split(name, "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}
	return fmt.Sprintf("https://huggingface.co/%s/resolve/main/%s", repoID, strings.Join(segments, "/"))
}

// fetchJob fetches files, of which the last ones are the model itself (modelPath
// is its first part), and writes the model's metadata next to it. Files that are
// already there and intact are not fetched again.
func (s *Store) fetchJob(ctx context.Context, entry *downloadEntry, repoID, filename, modelPath string, files []jobFile, expectedSize int64) error {
	s.mu.Lock()
	entry.modelPath = modelPath
	s.mu.Unlock()

	sizeOf := func(f jobFile) int64 {
		if f.item.Size == 0 && f.item.Path == filename {
			return expectedSize
		}
		return f.item.Size
	}
	var total, done, need int64
	var missing []jobFile
	for _, f := range files {
		total += sizeOf(f)
	}
	s.showProgress(entry, done, total, "")
	for _, f := range files {
		if existingModelMatches(ctx, f.dest, f.item) {
			done += f.item.Size
			continue
		}
		missing = append(missing, f)
		need += max(sizeOf(f)-download.PartialSize(f.dest), 0)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(missing) > 0 {
		// All of it at once: the first part of a model is no use when the second one
		// does not fit.
		if err := download.CheckSpace(s.modelsDir, need); err != nil {
			return err
		}
	}

	relModel, err := filepath.Rel(s.modelsDir, modelPath)
	if err != nil {
		return err
	}
	for _, f := range missing {
		var pace speed
		offset := done
		rest := total - done - sizeOf(f) // what the files after this one bring
		size := sizeOf(f)
		err := download.Fetch(ctx, download.Options{
			URL: fileURL(repoID, f.item.Path), Dest: f.dest, Size: f.item.Size, SHA256: f.sha256(),
			Transport: s.transport, Backoff: s.retryDelay,
			Tag: map[string]string{
				"repo": repoID, "file": filename, "model": filepath.ToSlash(relModel),
				"before": strconv.FormatInt(done, 10), "total": strconv.FormatInt(total, 10),
			},
			OnProgress: func(got, all int64) {
				if all > 0 {
					size = all
				}
				s.showProgress(entry, offset+got, offset+size+rest, pace.at(got))
			},
		})
		if err != nil {
			if isProjector(f.item.Path) && f.item.Path != filename {
				return fmt.Errorf("download multimodal projector %s: %w", f.item.Path, err)
			}
			return err
		}
		if fi, err := os.Stat(f.dest); err == nil {
			size = fi.Size()
		}
		done = offset + size
		total = done + rest
		s.mu.Lock()
		entry.fetched = append(entry.fetched, f.dest)
		s.mu.Unlock()
	}
	s.showProgress(entry, total, total, "")
	s.writeModelMeta(ctx, repoID, filename, modelPath)
	return nil
}

// showProgress updates the row. 100 % is said only when the whole job is done.
func (s *Store) showProgress(entry *downloadEntry, done, total int64, speed string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry.progress.Downloaded, entry.progress.TotalBytes, entry.progress.Speed = done, total, speed
	if total > 0 {
		entry.progress.Percent = min(float64(done)/float64(total)*100, 99)
	}
}

// speed measures how fast a transfer runs: over the last seconds, and without
// what an earlier attempt had already brought.
type speed struct {
	started, since time.Time
	from           int64
	shown          string
}

func (p *speed) at(done int64) string {
	now := time.Now()
	if p.started.IsZero() || done < p.from {
		p.started, p.since, p.from = now, now, done
		return p.shown
	}
	if d := now.Sub(p.since); d >= 3*time.Second || (p.since.Equal(p.started) && d >= 500*time.Millisecond) {
		p.shown = formatSpeed(float64(done-p.from) / d.Seconds())
		if d >= 3*time.Second {
			p.since, p.from = now, done
		}
	}
	return p.shown
}

// writeModelMeta saves what the repository says about the model (tool-calling
// capability etc.) as a sidecar. When it cannot be asked, the repository's name is
// saved alone: ListLocalModels has no other source for it.
func (s *Store) writeModelMeta(ctx context.Context, repoID, filename, modelPath string) {
	meta, err := s.fetchModelMeta(ctx, repoID)
	if err != nil {
		logx.Printf("modelstore: fetchModelMeta skipped for %s: %v", repoID, err)
		meta = &modelMeta{RepoID: repoID}
	}
	meta.SourceFilename = filename
	if err := saveModelMeta(modelPath, meta); err != nil {
		logx.Printf("modelstore: saveModelMeta failed for %s: %v", modelPath, err)
	}
}
