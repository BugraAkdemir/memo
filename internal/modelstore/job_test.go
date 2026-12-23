package modelstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type repoFile struct{ name, content string }

// serveRepo adds a Hugging Face repository to mux. gate, when set, sees every
// file request first and answers it itself when it returns true.
func serveRepo(mux *http.ServeMux, repo string, files []repoFile, gate func(w http.ResponseWriter, r *http.Request, f repoFile) bool) {
	var tree []hfTreeItem
	for _, f := range files {
		sum := sha256.Sum256([]byte(f.content))
		tree = append(tree, hfTreeItem{Path: f.name, Size: int64(len(f.content)), LFS: &hfLFS{OID: hex.EncodeToString(sum[:])}})
		mux.HandleFunc("/"+repo+"/resolve/main/"+f.name, func(w http.ResponseWriter, r *http.Request) {
			if gate != nil && gate(w, r, f) {
				return
			}
			http.ServeContent(w, r, "", time.Time{}, strings.NewReader(f.content))
		})
	}
	mux.HandleFunc("/api/models/"+repo+"/tree/main", func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(tree) })
	mux.HandleFunc("/api/models/"+repo, func(w http.ResponseWriter, r *http.Request) { _ = json.NewEncoder(w).Encode(hfModelInfo{}) })
}

func parts(stem string, contents ...string) []repoFile {
	var out []repoFile
	for i, c := range contents {
		out = append(out, repoFile{fmt.Sprintf("%s-%05d-of-%05d.gguf", stem, i+1, len(contents)), c})
	}
	return out
}

func TestSplitModelIsOneModel(t *testing.T) {
	const repo = "acme/big"
	mux := http.NewServeMux()
	files := append(parts("big-Q4", "first", "second!", "third"), parts("broken", "a", "b")[0], repoFile{"small.gguf", "small"})
	serveRepo(mux, repo, files, nil)
	store, dir := newTestStore(t, mux)

	listed, err := store.GetModelFiles(repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0] != (GGUFFile{Filename: "big-Q4-00001-of-00003.gguf", Size: 17, Parts: 3}) || listed[1].Filename != "small.gguf" {
		t.Fatalf("files: %+v", listed)
	}

	// Asking for any part fetches the model.
	if err := store.DownloadModel(repo, "big-Q4-00002-of-00003.gguf", 0); err != nil {
		t.Fatal(err)
	}
	p := waitDownload(t, store, repo, "big-Q4-00001-of-00003.gguf")
	if p.Error != "" || p.Percent != 100 || p.Downloaded != 17 || p.TotalBytes != 17 {
		t.Fatalf("progress: %+v", p)
	}
	models := store.ListLocalModels()
	if len(models) != 1 || models[0].Size != 17 || models[0].MissingParts != 0 || models[0].RepoID != repo ||
		models[0].Path != filepath.Join(dir, "big-Q4-00001-of-00003.gguf") {
		t.Fatalf("models: %+v", models)
	}
	if err := store.DeleteLocalModel(models[0].Path); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(dir); len(left) != 0 {
		t.Fatalf("parts left after delete: %v", left)
	}
}

func TestSplitModelWithMissingPartsIsListedAsIncomplete(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "m-00002-of-00003.gguf"), []byte("12345"), 0644); err != nil {
		t.Fatal(err)
	}
	models := (&Store{modelsDir: dir}).ListLocalModels()
	if len(models) != 1 || models[0].MissingParts != 2 || models[0].Size != 5 {
		t.Fatalf("models: %+v", models)
	}
}

// A download that failed, or that Memo was closed in the middle of, goes on where
// it stopped.
func TestDownloadContinuesAfterARestart(t *testing.T) {
	const repo = "acme/big"
	const first, second = "big-00001-of-00002.gguf", "big-00002-of-00002.gguf"
	var broken atomic.Bool
	broken.Store(true)
	var firstRequests atomic.Int32
	mux := http.NewServeMux()
	serveRepo(mux, repo, parts("big", "0123456789", "abcdefghij"), func(w http.ResponseWriter, r *http.Request, f repoFile) bool {
		if f.name == first {
			firstRequests.Add(1)
			return false
		}
		if !broken.Load() {
			if got := r.Header.Get("Range"); got != "bytes=4-" {
				t.Errorf("Range = %q, want the rest", got)
			}
			return false
		}
		if r.Header.Get("Range") != "" {
			http.Error(w, "away", http.StatusBadGateway)
			return true
		}
		w.Header().Set("Content-Length", "10")
		_, _ = w.Write([]byte(f.content[:4]))
		return true
	})
	store, dir := newTestStore(t, mux)
	if err := store.DownloadModel(repo, first, 0); err != nil {
		t.Fatal(err)
	}
	p := waitDownload(t, store, repo, first)
	if p.Error == "" || p.Err == nil || !p.Active || p.Downloaded != 14 {
		t.Fatalf("progress after the failure: %+v", p)
	}
	if models := store.ListLocalModels(); len(models) != 0 {
		t.Fatalf("half a model listed: %+v", models)
	}

	again := New(dir)
	again.transport, again.client.Transport, again.retryDelay = store.transport, store.transport, time.Millisecond
	rows := again.GetDownloadProgress()
	if len(rows) != 1 || !errors.Is(rows[0].Err, ErrInterrupted) || rows[0].RepoID != repo || rows[0].Filename != first ||
		rows[0].Downloaded != 14 || rows[0].TotalBytes != 20 {
		t.Fatalf("rows after a restart: %+v", rows)
	}
	broken.Store(false)
	if err := again.DownloadModel(repo, first, 0); err != nil {
		t.Fatal(err)
	}
	if err := again.WaitDownload(context.Background(), repo, first); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, second)); string(got) != "abcdefghij" {
		t.Fatalf("second part: %q", got)
	}
	if n := firstRequests.Load(); n != 1 {
		t.Fatalf("the finished part was asked for %d times", n)
	}
}

func TestDismissingAFailedDownloadFreesItsSpace(t *testing.T) {
	const repo = "acme/big"
	const first = "big-00001-of-00002.gguf"
	mux := http.NewServeMux()
	serveRepo(mux, repo, parts("big", "0123456789", "abcdefghij"), func(w http.ResponseWriter, r *http.Request, f repoFile) bool {
		if f.name == first {
			return false
		}
		http.Error(w, "gone", http.StatusForbidden)
		return true
	})
	store, dir := newTestStore(t, mux)
	if err := store.DownloadModel(repo, first, 0); err != nil {
		t.Fatal(err)
	}
	if p := waitDownload(t, store, repo, first); p.Error == "" {
		t.Fatalf("progress: %+v", p)
	}
	store.CancelDownload(repo, first)
	if left, _ := os.ReadDir(dir); len(left) != 0 || len(store.GetDownloadProgress()) != 0 {
		t.Fatalf("left: %v %v", left, store.GetDownloadProgress())
	}
}

// ─── Import ──────────────────────────────────────────────────────

func writeModel(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("GGUF"+content), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func wantContent(t *testing.T, path, content string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "GGUF"+content {
		t.Fatalf("%s: %q %v", path, got, err)
	}
}

// Picking a file that already lies in the models folder used to empty it.
func TestImportLeavesAModelInTheFolderAlone(t *testing.T) {
	dir := t.TempDir()
	path := writeModel(t, filepath.Join(dir, "mine.gguf"), "weights")
	name, err := New(dir).ImportLocalModel(path)
	if err != nil || name != "" {
		t.Fatalf("import: %q %v", name, err)
	}
	wantContent(t, path, "weights")
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("folder: %v", entries)
	}
}

func TestImportKeepsAnotherModelWithTheSameName(t *testing.T) {
	dir, from := t.TempDir(), t.TempDir()
	writeModel(t, filepath.Join(dir, "model.gguf"), "old")
	src := writeModel(t, filepath.Join(from, "model.gguf"), "new")
	store := New(dir)
	for range 2 { // the second time it is there already
		if _, err := store.ImportLocalModel(src); err != nil {
			t.Fatal(err)
		}
	}
	wantContent(t, filepath.Join(dir, "model.gguf"), "old")
	wantContent(t, filepath.Join(dir, "model (2).gguf"), "new")
}

func TestImportRefusesWhatIsNotAModel(t *testing.T) {
	dir, from := t.TempDir(), t.TempDir()
	store := New(dir)
	text := filepath.Join(from, "notes.gguf")
	if err := os.WriteFile(text, []byte("hello, this is text"), 0644); err != nil {
		t.Fatal(err)
	}
	refused := func(path string, want error) {
		t.Helper()
		if _, err := store.ImportLocalModel(path); !errors.Is(err, want) {
			t.Errorf("%s: got %v, want %v", filepath.Base(path), err, want)
		}
	}
	refused(text, ErrNotAModel)
	refused(writeModel(t, filepath.Join(from, "weights.bin"), "x"), ErrNotAModel)
	refused(writeModel(t, filepath.Join(from, "mmproj-F16.gguf"), "x"), ErrProjectorOnly)
	refused(writeModel(t, filepath.Join(from, "big-00001-of-00002.gguf"), "x"), ErrMissingParts)
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("folder: %v", entries)
	}
}

// On another disk the files are copied, as a row in the download list.
func TestImportCopiesAcrossDisks(t *testing.T) {
	old := linkFile
	linkFile = func(string, string) error { return errors.New("another disk") }
	t.Cleanup(func() { linkFile = old })
	dir, from := t.TempDir(), t.TempDir()
	src := writeModel(t, filepath.Join(from, "eye-Q4_K_M-00001-of-00002.gguf"), "one")
	writeModel(t, filepath.Join(from, "eye-Q4_K_M-00002-of-00002.gguf"), "two")
	writeModel(t, filepath.Join(from, "mmproj-eye-F16.gguf"), "sees")
	writeModel(t, filepath.Join(from, "other.gguf"), "unrelated")
	store := New(dir)
	name, err := store.ImportLocalModel(src)
	if err != nil || name != "eye-Q4_K_M-00001-of-00002.gguf" {
		t.Fatalf("import: %q %v", name, err)
	}
	if err := store.WaitDownload(context.Background(), "", name); err != nil {
		t.Fatal(err)
	}
	rows := store.GetDownloadProgress()
	if len(rows) != 1 || rows[0].Kind != "import" || rows[0].Percent != 100 || rows[0].Downloaded != 22 {
		t.Fatalf("rows: %+v", rows)
	}
	models := store.ListLocalModels()
	if len(models) != 1 || models[0].MissingParts != 0 || models[0].MmprojPath == "" {
		t.Fatalf("models: %+v", models)
	}
	wantContent(t, models[0].MmprojPath, "sees")
}
