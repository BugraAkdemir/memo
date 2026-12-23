package modelstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"memo/internal/download"
	"memo/internal/gguf"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var (
	// ErrNotAModel means the chosen file is not a GGUF model.
	ErrNotAModel = errors.New("modelstore: not a GGUF model file")
	// ErrProjectorOnly means the chosen file is a vision add-on, not a model.
	ErrProjectorOnly = errors.New("modelstore: this is the vision add-on of a model, not a model")
	// ErrTooLarge means the file is beyond maxImportSize.
	ErrTooLarge = errors.New("modelstore: file too large")
)

const maxImportSize int64 = 50 << 30 // 50 GiB — covers virtually all LLM models

// linkFile puts a file into the models folder without copying it. A seam for
// tests: they run on one disk, where it always works.
var linkFile = os.Link

type importFile struct {
	src, dest string
	size      int64
}

// ImportLocalModel adds a GGUF file of this computer to the models folder, with
// its other parts and its vision add-on when they lie next to it. On the same
// disk that takes no time and no space (a hard link); otherwise the copy runs as
// a job in the download list. It returns the name the job is listed under, ""
// when there is nothing to wait for.
//
// The original is never changed, and neither is a model that already has the same
// name: the new one gets a number then.
func (s *Store) ImportLocalModel(sourcePath string) (string, error) {
	files, err := s.planImport(sourcePath)
	if err != nil || len(files) == 0 {
		return "", err
	}
	if linkAll(files) {
		return "", nil
	}
	var total int64
	for _, f := range files {
		total += f.size
	}
	if err := download.CheckSpace(s.modelsDir, total); err != nil {
		return "", err
	}
	name := filepath.Base(files[0].dest)
	err = s.start(&DownloadProgress{Filename: name, TotalBytes: total, Kind: "import"},
		func(ctx context.Context, entry *downloadEntry) error {
			s.mu.Lock()
			entry.modelPath = files[0].dest
			s.mu.Unlock()
			err := s.copyFiles(ctx, entry, files, total)
			if err != nil {
				s.discard(entry) // half a copy cannot be continued
			}
			return err
		})
	if err != nil {
		return "", err
	}
	return name, nil
}

// planImport checks the source and decides where its files go. No files means the
// model is in the models folder already.
func (s *Store) planImport(sourcePath string) ([]importFile, error) {
	source, err := filepath.Abs(sourcePath)
	if err != nil {
		return nil, err
	}
	// A link to the model would become a link in the models folder, broken as soon
	// as the original moves.
	if source, err = filepath.EvalSymlinks(source); err != nil {
		return nil, err
	}
	info, err := os.Stat(source)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("source is a directory")
	}
	if isProjector(filepath.Base(source)) {
		return nil, ErrProjectorOnly
	}
	if err := os.MkdirAll(s.modelsDir, 0755); err != nil {
		return nil, fmt.Errorf("create dir: %w", err)
	}
	if s.contains(source) {
		return nil, nil
	}

	sources := gguf.Parts(source)
	files := make([]importFile, 0, len(sources)+1)
	var total int64
	for _, src := range sources {
		fi, err := os.Stat(src)
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("%w: %s", ErrMissingParts, filepath.Base(src))
		}
		if err != nil {
			return nil, err
		}
		if !isGGUF(src) {
			return nil, fmt.Errorf("%w: %s", ErrNotAModel, filepath.Base(src))
		}
		total += fi.Size()
		files = append(files, importFile{src: src, size: fi.Size()})
	}
	if total > maxImportSize {
		return nil, fmt.Errorf("%w (%d bytes, max %d bytes)", ErrTooLarge, total, maxImportSize)
	}

	dests, same := s.freeNames(sources[0])
	if same {
		return nil, nil
	}
	for i := range files {
		files[i].dest = dests[i]
	}
	if projector := findImportProjector(source); projector != "" {
		if fi, err := os.Stat(projector); err == nil && isGGUF(projector) {
			files = append(files, importFile{src: projector, dest: filepath.Join(dests[0]+".mmproj", "mmproj.gguf"), size: fi.Size()})
		}
	}
	return files, nil
}

// contains reports whether path lies in the models folder.
func (s *Store) contains(path string) bool {
	dir, err := filepath.Abs(s.modelsDir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// isGGUF looks at the first bytes of the file, not only at its name.
func isGGUF(path string) bool {
	if !strings.EqualFold(filepath.Ext(path), ".gguf") {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 4)
	_, err = io.ReadFull(f, head)
	return err == nil && string(head) == "GGUF"
}

// freeNames returns where the model at source (its first part) goes in the models
// folder: under its own name, or with a number when another model has that name.
// same means that this very file is there already.
func (s *Store) freeNames(source string) (dests []string, same bool) {
	name := filepath.Base(source)
	stem := gguf.SplitStem(name)
	if stem == "" {
		stem = strings.TrimSuffix(name, filepath.Ext(name))
	}
	ending := name[len(stem):]
	original, _ := os.Stat(source)
	for i := 1; ; i++ {
		candidate := name
		if i > 1 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ending)
		}
		dests = gguf.Parts(filepath.Join(s.modelsDir, candidate))
		free := true
		for _, dest := range dests {
			if fi, err := os.Lstat(dest); err == nil {
				free = false
				if original != nil && os.SameFile(original, fi) {
					return nil, true
				}
			}
			if download.PartialSize(dest) > 0 {
				free = false // on its way
			}
		}
		if free {
			return dests, false
		}
	}
}

// findImportProjector returns the vision add-on next to the model at source, or
// "". A folder like Downloads holds unrelated files, and the wrong add-on keeps a
// model from starting: it must carry the model's name, or the folder must hold
// this model and nothing else.
func findImportProjector(source string) string {
	entries, err := os.ReadDir(filepath.Dir(source))
	if err != nil {
		return ""
	}
	own := map[string]bool{}
	for _, part := range gguf.Parts(filepath.Base(source)) {
		own[part] = true
	}
	alone := true
	var projectors []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case e.IsDir():
		case isProjector(name):
			projectors = append(projectors, name)
		case strings.EqualFold(filepath.Ext(name), ".gguf") && !own[name]:
			alone = false
		}
	}
	stem := projectorStem(filepath.Base(source))
	for _, name := range projectors {
		if stem != "" && projectorStem(name) == stem {
			return filepath.Join(filepath.Dir(source), name)
		}
	}
	if alone && len(projectors) == 1 {
		return filepath.Join(filepath.Dir(source), projectors[0])
	}
	return ""
}

// linkAll puts every file into place without copying, or none of them.
func linkAll(files []importFile) bool {
	for i, f := range files {
		err := os.MkdirAll(filepath.Dir(f.dest), 0755)
		if err == nil {
			err = linkFile(f.src, f.dest)
		}
		if err != nil {
			for _, done := range files[:i] {
				_ = os.Remove(done.dest)
			}
			return false
		}
	}
	return true
}

func (s *Store) copyFiles(ctx context.Context, entry *downloadEntry, files []importFile, total int64) error {
	var done int64
	for _, f := range files {
		var pace speed
		offset := done
		if err := copyFile(ctx, f, func(copied int64) {
			s.showProgress(entry, offset+copied, total, pace.at(copied))
		}); err != nil {
			return err
		}
		done += f.size
		s.showProgress(entry, done, total, "")
		s.mu.Lock()
		entry.fetched = append(entry.fetched, f.dest)
		s.mu.Unlock()
	}
	return nil
}

// copyFile copies under a temporary name, so a copy that breaks off is never
// taken for a model.
func copyFile(ctx context.Context, f importFile, progress func(int64)) (err error) {
	in, err := os.Open(f.src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(f.dest), 0755); err != nil {
		return err
	}
	tmp := f.dest + ".downloading"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp)
		}
	}()

	buf := make([]byte, 1<<20)
	var copied int64
	var shown time.Time
	for {
		if err = ctx.Err(); err != nil {
			break
		}
		n, readErr := in.Read(buf)
		if n > 0 {
			if _, err = out.Write(buf[:n]); err != nil {
				err = download.WriteError(filepath.Dir(f.dest), err, f.size-copied)
				break
			}
			copied += int64(n)
			if time.Since(shown) >= 100*time.Millisecond {
				shown = time.Now()
				progress(copied)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			err = readErr
			break
		}
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && copied != f.size {
		err = fmt.Errorf("copied %d of %d bytes", copied, f.size)
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, f.dest)
}
