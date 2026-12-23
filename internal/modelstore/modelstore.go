package modelstore

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"memo/internal/download"
	"memo/internal/gguf"
	"memo/internal/logx"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ─── Types ───────────────────────────────────────────────────────

// HFModelResult represents a model returned from Hugging Face search.
type HFModelResult struct {
	ID           string   `json:"id"`
	Author       string   `json:"author"`
	Downloads    int      `json:"downloads"`
	Likes        int      `json:"likes"`
	Tags         []string `json:"tags"`
	LastModified string   `json:"lastModified"`
}

// modelMeta is stored as a sidecar JSON file (<model>.meta.json) next to each
// downloaded GGUF so we can surface HF capabilities without network calls.
type modelMeta struct {
	RepoID         string   `json:"repo_id"`
	SourceFilename string   `json:"source_filename,omitempty"`
	Tags           []string `json:"tags"`
	// SupportsTools is true if EITHER HF's own tags said so at download
	// time OR the GGUF file's own embedded chat template references
	// tool_calls (internal/gguf.Metadata.SupportsTools, read once and
	// folded in here by ListLocalModels — see GGUFMetaChecked) — either
	// source confirming it is enough, since HF tags on GGUF quantization
	// repos are frequently just missing even when the underlying model
	// genuinely supports tool calling.
	SupportsTools  bool `json:"supports_tools"`
	SupportsVision bool `json:"supports_vision"`
	SupportsCode   bool `json:"supports_code"`
	IsEmbedding    bool `json:"is_embedding_hf"` // from HF tags (distinct from filename heuristic)

	// MaxContext is the model's own trained context length, read once from
	// the GGUF file's metadata (internal/gguf.Metadata.ContextLength) and
	// cached here so ListLocalModels doesn't re-parse a multi-gigabyte file
	// on every poll. 0 means "checked, genuinely unknown" (see
	// GGUFMetaChecked), not "not yet checked."
	MaxContext int `json:"max_context,omitempty"`
	// GGUFMetaChecked distinguishes "we tried to read the GGUF header and
	// found nothing new" (MaxContext stays 0, SupportsTools stays whatever
	// HF tags said, correctly) from "this sidecar predates the GGUF-header
	// reading feature and has never been checked" (must still be attempted
	// once). Without this, a model whose architecture/template isn't
	// recognized would have its multi-gigabyte file's header re-read on
	// every single ListLocalModels call, forever.
	GGUFMetaChecked bool `json:"gguf_meta_checked,omitempty"`
}

// GGUFFile represents a model file within a HF repo. A model published in
// several files is one entry: the name of the first part, the size of all.
type GGUFFile struct {
	Filename string `json:"filename"`
	Size     int64  `json:"size"`
	Parts    int    `json:"parts,omitempty"` // number of files when there are several
}

// tagCapability maps known HuggingFace tags to a capability name.
var tagCapabilities = map[string]string{
	// Tool calling
	"function-calling": "tools",
	"tool-use":         "tools",
	"tool-calling":     "tools",
	"tools":            "tools",
	// Vision / multimodal
	"image-to-text":             "vision",
	"visual-question-answering": "vision",
	"image-text-to-text":        "vision",
	"vision":                    "vision",
	"multimodal":                "vision",
	// Code generation
	"code":            "code",
	"code-generation": "code",
	"coding":          "code",
	// Embeddings
	"feature-extraction":        "embedding",
	"sentence-similarity":       "embedding",
	"sentence-transformers":     "embedding",
	"text-embeddings-inference": "embedding",
}

// DownloadProgress tracks the state of an active download.
type DownloadProgress struct {
	Active     bool    `json:"active"`
	RepoID     string  `json:"repo_id"`
	Filename   string  `json:"filename"`
	TotalBytes int64   `json:"total_bytes"`
	Downloaded int64   `json:"downloaded"`
	Percent    float64 `json:"percent"`
	Speed      string  `json:"speed"`
	// Error is why it stopped; Active stays true so a client keeps showing it.
	Error string `json:"error,omitempty"`
	// Kind is "import" for a file of this computer that is being copied, "" for a
	// download.
	Kind string `json:"kind,omitempty"`
	// Err is Error as a value, for a caller that puts it into words.
	Err error `json:"-"`
}

// LocalModel represents a downloaded .gguf file on disk.
type LocalModel struct {
	RepoID         string   `json:"repo_id"`
	Filename       string   `json:"filename"`
	Size           int64    `json:"size"`
	Path           string   `json:"path"`
	IsEmbedding    bool     `json:"is_embedding"`
	MmprojPath     string   `json:"mmproj_path,omitempty"`
	SupportsTools  bool     `json:"supports_tools"`
	SupportsVision bool     `json:"supports_vision"`
	SupportsCode   bool     `json:"supports_code"`
	Tags           []string `json:"tags,omitempty"`
	// MaxContext is this model's own trained context length (read from its
	// GGUF metadata, see internal/gguf.Metadata.ContextLength), so a client
	// can bound a context-size control at what the model can actually
	// handle instead of accepting an arbitrary value that crashes
	// llama-server at startup. 0 means unknown — the file's architecture
	// wasn't one this reader recognizes the "<arch>.context_length"
	// convention for.
	MaxContext int `json:"max_context,omitempty"`
	// CtxSize is the context window the person chose for this model, 0 when Memo
	// picks one at start (filled in by App.ListLocalModels).
	CtxSize int `json:"ctx_size,omitempty"`
	// MissingParts is how many files of a model in several parts are not here; such
	// a model cannot start.
	MissingParts int `json:"missing_parts,omitempty"`
}

// findMmproj looks for a multimodal projector file next to the model.
func findMmproj(modelPath string) string {
	return gguf.FindMmproj(modelPath)
}

// IsEmbeddingModel reports whether a file is a memory (embedding) model, judged by
// its name like in ListLocalModels.
func IsEmbeddingModel(filename, repoID string) bool { return isEmbeddingModel(filename, repoID) }

// isEmbeddingModel checks if a model filename/repo suggests it's an embedding model.
func isEmbeddingModel(filename, repoID string) bool {
	lower := strings.ToLower(filename + " " + repoID)
	keywords := []string{"embed", "nomic", "bge", "e5-", "gte-", "mxbai-embed", "snowflake-arctic-embed"}
	for _, kw := range keywords {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// ─── HF API response types (internal) ────────────────────────────

// hfLFS carries the git-lfs blob metadata HF's tree API returns for any file
// tracked by LFS (in practice, every GGUF file — they're always well over
// the LFS size threshold). OID here is the SHA-256 of the actual file
// content, distinct from the tree item's own top-level "oid" (the git blob
// hash of the LFS pointer file, not the content).
type hfLFS struct {
	OID string `json:"oid"`
}

type hfTreeItem struct {
	Type string `json:"type,omitempty"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	LFS  *hfLFS `json:"lfs,omitempty"`
}

type hfModelInfo struct {
	Tags []string `json:"tags"`
}

// ─── Store ───────────────────────────────────────────────────────

// downloadEntry tracks one download or import: running, or failed and not yet
// dismissed. Fields are guarded by Store.mu; result is set before done closes.
type downloadEntry struct {
	progress  *DownloadProgress
	cancelFn  context.CancelFunc // nil once the worker has ended
	modelPath string             // where the model goes, "" until that is known
	fetched   []string           // files this job has finished
	done      chan struct{}
	result    error // nil = complete, context.Canceled = the person cancelled it
}

type Store struct {
	modelsDir string
	client    *http.Client
	// transport, when non-nil, replaces the default transport for both the
	// metadata client and the per-download client below — the only seam
	// tests need to point HF API/download calls at a local httptest server
	// instead of the real huggingface.co. nil in production, meaning the
	// normal DefaultTransport-based dialing.
	transport http.RoundTripper
	// retryDelay overrides the pause between download attempts in tests.
	retryDelay time.Duration

	mu        sync.RWMutex
	downloads map[string]*downloadEntry // key: downloadKey(repoID, filename)
	order     []string                  // insertion order of keys, for a stable list
}

func New(modelsDir string) *Store {
	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		logx.Printf("modelstore: cannot create models dir: %v", err)
	}
	s := &Store{
		modelsDir: modelsDir,
		client: &http.Client{
			Timeout: 30 * time.Second,
		},
		downloads: make(map[string]*downloadEntry),
	}
	s.restoreInterrupted()
	return s
}

// SetTransport replaces the connection to Hugging Face, for tests of the packages
// that use a Store.
func (s *Store) SetTransport(rt http.RoundTripper) {
	s.transport, s.client.Transport, s.retryDelay = rt, rt, time.Millisecond
}

// downloadKey uniquely identifies a download by repo + file, since the same
// repo can have multiple files downloading (e.g. a chat model + a separate
// mmproj file) and different repos can share a filename.
func downloadKey(repoID, filename string) string {
	return repoID + "/" + filename
}

// ─── Search ──────────────────────────────────────────────────────

func (s *Store) SearchModels(query string) ([]HFModelResult, error) {
	u := fmt.Sprintf(
		"https://huggingface.co/api/models?search=%s&filter=gguf&sort=downloads&direction=-1&limit=20",
		url.QueryEscape(query),
	)

	resp, err := s.client.Get(u)
	if err != nil {
		return nil, fmt.Errorf("modelstore.Search: %w", &download.NetworkError{Err: err})
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("modelstore.Search: %w", &download.StatusError{Code: resp.StatusCode})
	}

	var results []HFModelResult
	if err := json.NewDecoder(resp.Body).Decode(&results); err != nil {
		return nil, fmt.Errorf("modelstore.Search: decode: %w", err)
	}

	// HF's model-search API response (confirmed by hitting it directly) has
	// no top-level "author" field at all — only "id" ("google/gemma-2b"),
	// "likes", "downloads", "tags", etc. HFModelResult.Author therefore
	// always decoded to "" here, silently, for every single search result:
	// the frontend's AuthorAvatar had nothing to look up (empty org/user
	// name), so every avatar in Discover fell back to its "?" empty-string
	// placeholder regardless of the real repo owner.
	for i := range results {
		if results[i].Author == "" {
			results[i].Author = authorFromRepoID(results[i].ID)
		}
	}

	return results, nil
}

// authorFromRepoID derives the org/user namespace from a HF repo ID
// ("google/gemma-2b" -> "google"), same convention DiscoverItem.fromCurated
// already uses on the Flutter side for curated entries. Returns "" for an
// ID with no namespace segment at all (malformed, shouldn't happen for a
// real HF repo ID, but this must not panic on one).
func authorFromRepoID(id string) string {
	if slash := strings.Index(id, "/"); slash > 0 {
		return id[:slash]
	}
	return ""
}

// ─── Get files for a repo ────────────────────────────────────────

func (s *Store) GetModelFiles(repoID string) ([]GGUFFile, error) {
	tree, err := s.modelTree(context.Background(), repoID)
	if err != nil {
		return nil, err
	}

	sizes := map[string]int64{}
	for _, item := range tree {
		if item.Type != "directory" {
			sizes[item.Path] = item.Size
		}
	}
	var files []GGUFFile
	for _, item := range tree {
		if item.Type == "directory" || !validRepoFile(item.Path) {
			continue
		}
		file := GGUFFile{Filename: item.Path, Size: item.Size}
		if parts := gguf.Parts(item.Path); len(parts) > 1 {
			if item.Path != parts[0] {
				continue // counted with its first part
			}
			file.Size, file.Parts = 0, len(parts)
			complete := true
			for _, part := range parts {
				size, ok := sizes[part]
				complete = complete && ok
				file.Size += size
			}
			if !complete {
				continue // the repository itself lacks a part: useless
			}
		}
		files = append(files, file)
	}

	return files, nil
}

// ─── HF Metadata ─────────────────────────────────────────────────

// fetchModelMeta calls the HF API to retrieve tags for a repo and returns
// a populated modelMeta. Non-fatal on error — caller logs and moves on.
func (s *Store) fetchModelMeta(ctx context.Context, repoID string) (*modelMeta, error) {
	u := fmt.Sprintf("https://huggingface.co/api/models/%s", repoID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetchModelMeta: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("fetchModelMeta: status %d: %s", resp.StatusCode, string(body))
	}

	var info hfModelInfo
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return nil, fmt.Errorf("fetchModelMeta: decode: %w", err)
	}

	caps := map[string]bool{}
	for _, tag := range info.Tags {
		if cap, ok := tagCapabilities[strings.ToLower(tag)]; ok {
			caps[cap] = true
		}
	}

	return &modelMeta{
		RepoID:         repoID,
		Tags:           info.Tags,
		SupportsTools:  caps["tools"],
		SupportsVision: caps["vision"],
		SupportsCode:   caps["code"],
		IsEmbedding:    caps["embedding"],
	}, nil
}

// saveModelMeta writes a modelMeta as a JSON sidecar next to destPath.
func saveModelMeta(destPath string, meta *modelMeta) error {
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(destPath+".meta.json", data, 0644)
}

// loadModelMeta reads the sidecar JSON for a GGUF file, if it exists.
func loadModelMeta(ggufPath string) *modelMeta {
	data, err := os.ReadFile(ggufPath + ".meta.json")
	if err != nil {
		return nil
	}
	var meta modelMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil
	}
	return &meta
}

// ─── Progress & Cancel ───────────────────────────────────────────

// GetDownloadProgress returns every currently tracked download (active, or
// errored and not yet dismissed), oldest-started first.
func (s *Store) GetDownloadProgress() []*DownloadProgress {
	s.mu.RLock()
	defer s.mu.RUnlock()

	out := make([]*DownloadProgress, 0, len(s.order))
	for _, key := range s.order {
		entry, ok := s.downloads[key]
		if !ok {
			continue
		}
		p := *entry.progress
		out = append(out, &p)
	}
	return out
}

// ─── Local Model Management ─────────────────────────────────────

func (s *Store) ListLocalModels() []LocalModel {
	var models []LocalModel
	unfinished := s.unfinishedPaths()

	err := filepath.Walk(s.modelsDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // skip errors
		}
		if info.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(info.Name()), ".gguf") {
			return nil
		}
		// Skip in-progress downloads
		if strings.HasSuffix(info.Name(), ".downloading") {
			return nil
		}
		// Skip multimodal projector files (they are not standalone models)
		lower := strings.ToLower(info.Name())
		if strings.Contains(lower, "mmproj") || strings.Contains(lower, "multimodal") {
			return nil
		}

		size, missing := info.Size(), 0
		if parts := gguf.Parts(path); len(parts) > 1 {
			first := ""
			for _, part := range parts {
				if _, err := os.Stat(part); err != nil {
					missing++
				} else if first == "" {
					first = part
				}
			}
			if path != first || (missing > 0 && unfinished[parts[0]]) {
				return nil // listed with its first part, or still on its way
			}
			size = gguf.FileSize(path)
		}

		relPath, _ := filepath.Rel(s.modelsDir, path)
		parts := strings.SplitN(relPath, string(os.PathSeparator), 2)

		repoID := ""
		if len(parts) >= 2 {
			repoID = unsanitizePath(parts[0])
		}

		lm := LocalModel{
			RepoID:       repoID,
			Filename:     info.Name(),
			Size:         size,
			Path:         path,
			IsEmbedding:  isEmbeddingModel(info.Name(), repoID),
			MmprojPath:   findMmproj(path),
			MissingParts: missing,
		}
		meta := loadModelMeta(path)
		if meta != nil {
			// Preserve the HF-relative filename for nested downloads so the
			// model picker can match the downloaded file to its repository entry.
			if validRepoFile(meta.SourceFilename) {
				lm.Filename = meta.SourceFilename
			}
			lm.SupportsTools = meta.SupportsTools
			lm.SupportsVision = meta.SupportsVision
			lm.SupportsCode = meta.SupportsCode
			lm.Tags = meta.Tags
			if meta.RepoID != "" {
				lm.RepoID = meta.RepoID
			}
		}
		// Read (and cache) the model's real max context length + whether its
		// own chat template actually supports tool calling, straight from
		// its GGUF header, the first time we see it — GGUFMetaChecked makes
		// this a one-time cost per file, not a re-parse of a possibly
		// multi-gigabyte file on every ListLocalModels poll. SupportsTools
		// is OR'd with whatever HF's tags already said (see modelMeta's doc
		// comment) rather than replaced — either source confirming it is
		// enough, and this can only add true positives HF tags missed,
		// never remove a real one.
		if meta == nil || !meta.GGUFMetaChecked {
			ggufMeta, err := gguf.Read(path)
			if err != nil {
				logx.Printf("modelstore: read gguf metadata for %s: %v", path, err)
			}
			if meta == nil {
				meta = &modelMeta{RepoID: lm.RepoID}
			}
			meta.MaxContext = ggufMeta.ContextLength
			meta.SupportsTools = meta.SupportsTools || ggufMeta.SupportsTools
			meta.GGUFMetaChecked = true
			if err := saveModelMeta(path, meta); err != nil {
				logx.Printf("modelstore: cache gguf metadata for %s: %v", path, err)
			}
		}
		lm.MaxContext = meta.MaxContext
		lm.SupportsTools = meta.SupportsTools
		models = append(models, lm)

		return nil
	})

	if err != nil {
		logx.Printf("modelstore: walk error: %v", err)
	}

	return models
}

func (s *Store) DeleteLocalModel(path string) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	absModelsDir, err := filepath.Abs(s.modelsDir)
	if err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	// Resolve symlinks to prevent TOCTOU symlink attacks.
	absPath, err = filepath.EvalSymlinks(absPath)
	if err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	evalModelsDir, err := filepath.EvalSymlinks(absModelsDir)
	if err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	if !strings.HasPrefix(absPath, evalModelsDir) {
		return fmt.Errorf("modelstore.Delete: path outside models directory")
	}

	// Re-resolve symlinks right before removal to minimize TOCTOU window.
	// An attacker could replace the resolved path with a symlink between
	// the initial EvalSymlinks call and os.Remove.
	resolved, err := filepath.EvalSymlinks(absPath)
	if err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	if !strings.HasPrefix(resolved, evalModelsDir) {
		return fmt.Errorf("modelstore.Delete: path outside models directory after re-resolution")
	}

	if err := os.Remove(resolved); err != nil {
		return fmt.Errorf("modelstore.Delete: %w", err)
	}
	for _, part := range gguf.Parts(resolved) {
		if part == resolved {
			continue
		}
		for _, p := range []string{part, part + ".meta.json"} {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				return fmt.Errorf("modelstore.Delete: %w", err)
			}
		}
	}

	// Only this model owns the automatically downloaded projector directory.
	if err := os.RemoveAll(resolved + ".mmproj"); err != nil {
		return fmt.Errorf("modelstore.Delete: projector: %w", err)
	}
	if err := os.Remove(resolved + ".meta.json"); err != nil && !os.IsNotExist(err) {
		return err
	}
	// Clean up empty parent directories
	dir := filepath.Dir(resolved)
	for dir != absModelsDir {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) > 0 {
			break
		}
		os.Remove(dir)
		dir = filepath.Dir(dir)
	}

	return nil
}

// ─── Helpers ─────────────────────────────────────────────────────

// unsanitizePath reverses the "/" → "__" directory-name encoding older Memo
// versions used when downloads were nested one level under modelsDir as
// modelsDir/<sanitized-repoID>/<filename>.gguf (see ListLocalModels' relPath
// split below). Downloads are flat now (no subdirectory — see doDownload's
// destPath), so nothing writes a sanitized name anymore, but ListLocalModels
// still needs to read repoID back out of any such directory left over from a
// pre-existing install.
func unsanitizePath(dirName string) string {
	return strings.ReplaceAll(dirName, "__", "/")
}

func formatSpeed(bytesPerSec float64) string {
	switch {
	case bytesPerSec >= 1024*1024*1024:
		return fmt.Sprintf("%.1f GB/s", bytesPerSec/(1024*1024*1024))
	case bytesPerSec >= 1024*1024:
		return fmt.Sprintf("%.1f MB/s", bytesPerSec/(1024*1024))
	case bytesPerSec >= 1024:
		return fmt.Sprintf("%.1f KB/s", bytesPerSec/1024)
	default:
		return fmt.Sprintf("%.0f B/s", bytesPerSec)
	}
}
