package llama

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"memo/internal/download"
	"memo/internal/logx"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// copyFile copies a file from src to dst with the given permissions.
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}

// The steps of an installation, as clients see them.
const (
	InstallDownloading = "download"
	InstallUnpacking   = "install"
	InstallBuilding    = "build" // from source, when there is no ready-made engine
)

// InstallStatus is what a client shows while the engine is being installed.
type InstallStatus struct {
	Running bool   `json:"running"`
	Step    string `json:"step,omitempty"`
	Percent int    `json:"percent,omitempty"`
	Error   string `json:"error,omitempty"` // why the last installation failed
}

// Installer manages the automated installation of llama-server.
type Installer struct {
	BaseDir string
	// Progress is told which step runs and how much of it is done, may be nil.
	Progress func(step string, percent int)
	// BeforeReplace runs when the new engine is ready to take the place of an
	// earlier one: whatever runs from there has to stop. May be nil.
	BeforeReplace func() error

	// Transport replaces http.DefaultTransport (a test seam).
	Transport http.RoundTripper
}

func NewInstaller(baseDir string) *Installer {
	return &Installer{BaseDir: baseDir}
}

// HasGPUSupport checks if the installed binaries in binPath's directory contain GPU dynamic libraries
func HasGPUSupport(binPath string, gpuType GPUType) bool {
	if gpuType == GPUTypeCPU {
		return true
	}
	dir := filepath.Dir(binPath)
	files, err := os.ReadDir(dir)
	if err != nil {
		return false
	}

	gType := strings.ToLower(string(gpuType))

	for _, file := range files {
		if file.IsDir() {
			continue
		}
		name := strings.ToLower(file.Name())
		// Look for ggml backend dynamic libraries
		// e.g., libggml-cuda.so, ggml-cuda.dll, libggml-vulkan.so, ggml-vulkan.dll, libggml-hip.so, etc.
		if strings.Contains(name, "ggml") && (strings.HasSuffix(name, ".so") || strings.HasSuffix(name, ".dll") || strings.Contains(name, ".so.")) {
			if gType == "nvidia" && (strings.Contains(name, "cuda") || strings.Contains(name, "vulkan")) {
				return true
			}
			if gType == "amd" && (strings.Contains(name, "hip") || strings.Contains(name, "rocm") || strings.Contains(name, "vulkan")) {
				return true
			}
		}
	}
	return false
}

// CheckPrerequisites verifies build tools on Linux/macOS.
// On Windows, pre-built binaries are downloaded — no build tools needed.
func (i *Installer) CheckPrerequisites() error {
	if goruntime.GOOS == "windows" {
		return nil
	}
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is not installed")
	}
	if _, err := exec.LookPath("cmake"); err != nil {
		return fmt.Errorf("cmake is not installed")
	}
	hasGCC := func() bool { _, e := exec.LookPath("gcc"); return e == nil }
	hasClang := func() bool { _, e := exec.LookPath("clang"); return e == nil }
	if !hasGCC() && !hasClang() {
		return fmt.Errorf("C/C++ compiler (gcc or clang) is not installed")
	}
	return nil
}

// IsInstalled quickly checks if llama-server is available and compatible with the system's GPU.
func (i *Installer) IsInstalled(configuredPath string) bool {
	// 1. First, try to resolve via standard logic (which now includes bundled paths)
	if path, err := resolveBinary(configuredPath, ""); err == nil && path != "" {
		// If it's a bundled binary, we consider it "installed" regardless of dynamic GPU checks
		// because the user/bundler is responsible for providing the right one.
		normalized := filepath.ToSlash(path)
		if strings.Contains(normalized, "binaries/") || strings.HasPrefix(normalized, "bin/") {
			return true
		}
		
		_, err := os.Stat(path)
		if err == nil {
			return true
		}
	}

	return false
}

func (i *Installer) progress(step string, percent int) {
	if i.Progress != nil {
		i.Progress(step, percent)
	}
}

// Install downloads llama.cpp's own ready-made engine. On Linux and macOS it
// builds one from source when there is none that runs here, provided the tools for
// that are installed. It returns the path of llama-server.
func (i *Installer) Install(ctx context.Context, logger func(string)) (string, error) {
	path, err := i.installFromRelease(ctx, logger)
	if err == nil || ctx.Err() != nil || goruntime.GOOS == "windows" {
		return path, err
	}
	var offline *download.NetworkError
	if errors.As(err, &offline) {
		return "", err // the source code would not arrive either
	}
	if missing := i.CheckPrerequisites(); missing != nil {
		// Somebody without a compiler is not helped by hearing about it.
		logger(fmt.Sprintf("not building from source: %v", missing))
		return "", err
	}
	logger(fmt.Sprintf(T("GitHub'dan indirme başarısız (%v), kaynak kodu derlemeye geçiliyor...", "Download from GitHub failed (%v), falling back to source build..."), err))
	i.progress(InstallBuilding, 0)
	return i.installFromSource(ctx, logger)
}

// ─── Download a pre-built release ───────────────────────────────────────────

// llamaReleases is GitHub's address of llama.cpp's releases.
const llamaReleases = "https://api.github.com/repos/ggml-org/llama.cpp/releases/"

// nightlyTagFile is the only file of a stable release: it names the build
// ("b13368") whose release holds the programs.
const nightlyTagFile = "nightly-tag.txt"

var buildTag = regexp.MustCompile(`^b\d+$`)

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"` // "sha256:<hex>"
}

// assetPrefs lists the builds that suit a graphics card, best first. "" is the
// build for the processor alone, which runs everywhere. Vulkan drives AMD cards
// without ROCm being installed.
var assetPrefs = map[GPUType][]string{
	GPUTypeNVIDIA: {"cuda-12", "cuda", "vulkan", ""},
	GPUTypeAMD:    {"vulkan", ""},
}

// accelerators are the words in the name of a build that needs special hardware or
// software.
var accelerators = []string{"cuda", "vulkan", "rocm", "hip", "sycl", "openvino", "opencl", "kompute", "zdnn"}

func (i *Installer) installFromRelease(ctx context.Context, logger func(string)) (string, error) {
	logger(T("--- Memo AI Engine Kurulumu ---", "--- Memo AI Engine Installation ---"))
	i.progress(InstallDownloading, 0)
	rel, err := i.fetchRelease(ctx)
	if err != nil {
		return "", fmt.Errorf(T("sürüm bilgisi alınamadı: %w", "failed to fetch release info: %w"), err)
	}
	gpu := DetectGPU()
	logger(fmt.Sprintf(T("Sürüm: %s (%d paket bulundu)", "Release: %s (%d assets found)")+", GPU: %s", rel.TagName, len(rel.Assets), gpu.Description))
	asset, err := pickBestAsset(rel.Assets, gpu)
	if err != nil {
		return "", err
	}
	assets := append([]githubAsset{asset}, runtimeAssets(rel.Assets, asset)...)

	// Next to the engine, not in the system's temp folder, which is often a small
	// part of the memory. What arrived is kept for another try.
	downloads := filepath.Join(i.BaseDir, "engine-download")
	var total, done int64
	for _, a := range assets {
		total += a.Size
	}
	var archives []string
	for _, a := range assets {
		logger(fmt.Sprintf(T("İndiriliyor: %s", "Downloading: %s"), a.Name))
		dest := filepath.Join(downloads, filepath.Base(a.Name))
		sum, _ := strings.CutPrefix(a.Digest, "sha256:")
		offset := done
		if err := download.Fetch(ctx, download.Options{
			URL: a.BrowserDownloadURL, Dest: dest, Size: a.Size, SHA256: sum, Transport: i.Transport,
			OnProgress: func(got, _ int64) {
				if total > 0 {
					i.progress(InstallDownloading, int(min((offset+got)*100/total, 99)))
				}
			},
		}); err != nil {
			return "", fmt.Errorf(T("indirme başarısız: %w", "download failed: %w"), err)
		}
		done += a.Size
		archives = append(archives, dest)
	}

	i.progress(InstallUnpacking, 0)
	stage := filepath.Join(downloads, "unpacked")
	_ = os.RemoveAll(stage)
	defer os.RemoveAll(stage)
	if err := os.MkdirAll(stage, 0755); err != nil {
		return "", err
	}
	for _, archive := range archives {
		extract := extractZipToBin
		if strings.HasSuffix(strings.ToLower(archive), ".tar.gz") {
			extract = extractTarGzToBin
		}
		if err := extract(archive, stage, logger); err != nil {
			_ = os.Remove(archive)
			return "", fmt.Errorf(T("çıkarma başarısız: %w", "extraction failed: %w"), err)
		}
	}
	if err := runsHere(ctx, filepath.Join(stage, llamaServerBinary())); err != nil {
		_ = os.RemoveAll(downloads) // the same package would fail again
		return "", err
	}
	target, err := i.replaceEngine(stage)
	if err != nil {
		return "", err
	}
	_ = os.RemoveAll(downloads)
	logger(T("=== Kurulum Başarılı! ===", "=== Installation Successful! ==="))
	logger(fmt.Sprintf(T("Konum: %s", "Location: %s"), target))
	return target, nil
}

// runsHere starts the new engine far enough to know that it works on this
// computer: a build can need a newer system library than there is.
func runsHere(ctx context.Context, bin string) error {
	if _, err := os.Stat(bin); err != nil {
		return fmt.Errorf(T("%s paketin içinde yok", "%s is not in the package"), filepath.Base(bin))
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--version")
	cmd.Env = engineEnv(bin)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf(T("indirilen motor bu bilgisayarda çalışmıyor: %w: %s", "the downloaded engine does not run on this computer: %w: %s"), err, tailLogLines(string(out), 3))
	}
	return nil
}

// replaceEngine moves the files of stage into the bin folder and returns the path
// of llama-server there.
func (i *Installer) replaceEngine(stage string) (string, error) {
	if i.BeforeReplace != nil {
		if err := i.BeforeReplace(); err != nil {
			return "", err
		}
	}
	binDir := filepath.Join(i.BaseDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if err := os.Rename(filepath.Join(stage, e.Name()), filepath.Join(binDir, e.Name())); err != nil {
			return "", err
		}
	}
	return filepath.Join(binDir, llamaServerBinary()), nil
}

// fetchRelease returns the newest release that holds programs.
func (i *Installer) fetchRelease(ctx context.Context) (*githubRelease, error) {
	rel, err := i.release(ctx, "latest")
	if err != nil {
		return nil, err
	}
	for _, a := range rel.Assets {
		if a.Name != nightlyTagFile {
			continue
		}
		body, err := i.get(ctx, a.BrowserDownloadURL)
		if err != nil {
			return nil, err
		}
		tag := strings.TrimSpace(string(body))
		if !buildTag.MatchString(tag) {
			return nil, fmt.Errorf("%s says %.40q", nightlyTagFile, tag)
		}
		return i.release(ctx, "tags/"+tag)
	}
	return rel, nil
}

func (i *Installer) release(ctx context.Context, which string) (*githubRelease, error) {
	body, err := i.get(ctx, llamaReleases+which)
	if err != nil {
		return nil, err
	}
	var rel githubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, err
	}
	return &rel, nil
}

func (i *Installer) get(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "memo-app/1.0")
	resp, err := (&http.Client{Timeout: 30 * time.Second, Transport: i.Transport}).Do(req)
	if err != nil {
		return nil, &download.NetworkError{Err: err}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &download.StatusError{Code: resp.StatusCode}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, &download.NetworkError{Err: err}
	}
	return body, nil
}

func pickBestAsset(assets []githubAsset, gpu GPUInfo) (githubAsset, error) {
	return pickAssetFor(assets, gpu.Type, goruntime.GOOS, goruntime.GOARCH)
}

// pickAssetFor chooses among names like "llama-b13368-bin-ubuntu-vulkan-x64.tar.gz".
// A build for another processor is never chosen: it could not start.
func pickAssetFor(assets []githubAsset, gpu GPUType, goos, goarch string) (githubAsset, error) {
	platform := map[string]string{"windows": "-win-", "linux": "-ubuntu-", "darwin": "-macos-"}[goos]
	if platform == "" {
		return githubAsset{}, fmt.Errorf(T("desteklenmeyen platform: %s", "unsupported platform: %s"), goos)
	}
	ending := "-" + goarch
	if goarch == "amd64" {
		ending = "-x64"
	}
	if goos == "windows" {
		ending += ".zip"
	} else {
		ending += ".tar.gz"
	}
	prefs := assetPrefs[gpu]
	if prefs == nil || goos == "darwin" { // macOS builds drive the graphics side anyway
		prefs = []string{""}
	}
	for _, pref := range prefs {
		for _, a := range assets {
			name := strings.ToLower(a.Name)
			if !strings.HasPrefix(name, "llama-") || !strings.Contains(name, platform) || !strings.HasSuffix(name, ending) {
				continue
			}
			if pref == "" && !needsAccelerator(name) || pref != "" && strings.Contains(name, pref) {
				return a, nil
			}
		}
	}
	return githubAsset{}, fmt.Errorf(T("uygun %s paketi bulunamadı", "no suitable %s package found"), goos)
}

func needsAccelerator(name string) bool {
	return slices.ContainsFunc(accelerators, func(word string) bool { return strings.Contains(name, word) })
}

// runtimeAssets returns the package with NVIDIA's own libraries that belongs to a
// CUDA build. Without it such a build only runs where the CUDA toolkit is
// installed.
func runtimeAssets(assets []githubAsset, engine githubAsset) []githubAsset {
	name := strings.ToLower(engine.Name)
	at := strings.Index(name, "cuda-")
	if at < 0 {
		return nil
	}
	for _, a := range assets {
		other := strings.ToLower(a.Name)
		if strings.HasPrefix(other, "cudart-") && strings.HasSuffix(other, name[at:]) {
			return []githubAsset{a}
		}
	}
	return nil
}

// extractTarGzToBin extracts llama-server and shared libraries from a .tar.gz archive.
func extractTarGzToBin(archivePath, destDir string, logger func(string)) error {
	f, err := os.Open(archivePath)
	if err != nil {
		return err
	}
	defer f.Close()

	gr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf(T("gzip okuma hatası: %w", "gzip read error: %w"), err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	extracted := 0

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf(T("tar okuma hatası: %w", "tar read error: %w"), err)
		}

		if hdr.Typeflag == tar.TypeDir {
			continue
		}

		name := filepath.Base(hdr.Name)
		lname := strings.ToLower(name)

		// Extract llama-server/rpc-server binaries and shared libraries (.so, .dylib)
		isServerBin := name == "llama-server" || name == "rpc-server"
		isSharedLib := strings.HasSuffix(lname, ".so") || strings.Contains(lname, ".so.") || strings.HasSuffix(lname, ".dylib")
		if !isServerBin && !isSharedLib {
			continue
		}

		destPath := filepath.Join(destDir, name)

		if hdr.Typeflag == tar.TypeSymlink {
			if err := os.Remove(destPath); err != nil && !os.IsNotExist(err) {
				logger(fmt.Sprintf(T("Uyarı: Eski sembolik bağ silinemedi %s: %v", "Warning: failed to remove old symlink %s: %v"), name, err))
			}
			if err := os.Symlink(hdr.Linkname, destPath); err != nil {
				// Windows: copy instead of symlink (requires admin/Developer Mode)
				if goruntime.GOOS == "windows" {
					srcPath := filepath.Join(filepath.Dir(destPath), hdr.Linkname)
					if copyErr := copyFile(srcPath, destPath, 0755); copyErr == nil {
						logger(fmt.Sprintf(T("  Kopyalandı (symlink yerine): %s -> %s", "  Copied (instead of symlink): %s -> %s"), name, hdr.Linkname))
						extracted++
						continue
					}
				}
				logger(fmt.Sprintf(T("Uyarı: Sembolik bağ oluşturulamadı %s -> %s: %v", "Warning: failed to create symlink %s -> %s: %v"), name, hdr.Linkname, err))
			} else {
				logger(fmt.Sprintf(T("  Bağlandı: %s -> %s", "  Linked: %s -> %s"), name, hdr.Linkname))
				extracted++
			}
			continue
		}

		if err := extractFile(tr, destPath, name, logger); err != nil {
			logger(fmt.Sprintf(T("Uyarı: %s çıkarılamadı: %v", "Warning: failed to extract %s: %v"), name, err))
			continue
		}
		logger(fmt.Sprintf(T("  Çıkarıldı: %s", "  Extracted: %s"), name))
		extracted++
	}

	if extracted == 0 {
		return errors.New(T("tar.gz içinde hiçbir binary bulunamadı", "no binary found inside the tar.gz"))
	}
	return nil
}

func extractFile(tr *tar.Reader, destPath, name string, logger func(string)) error {
	out, err := os.OpenFile(destPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return fmt.Errorf(T("dosya oluşturulamadı: %w", "failed to create file: %w"), err)
	}
	defer out.Close()

	if _, err := io.Copy(out, tr); err != nil {
		return fmt.Errorf(T("kopyalanamadı: %w", "copy failed: %w"), err)
	}
	return nil
}

func extractZipToBin(zipPath, destDir string, logger func(string)) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return err
	}
	defer r.Close()

	extracted := 0
	for _, f := range r.File {
		// Flatten directory structure — only filename matters
		name := filepath.Base(f.Name)
		lname := strings.ToLower(name)

		// Only extract the server binaries and the libraries they need (.dll on
		// Windows, .dylib on macOS)
		isServerBin := name == "llama-server.exe" || name == "rpc-server.exe" || name == "llama-server" || name == "rpc-server"
		if !isServerBin && !strings.HasSuffix(lname, ".dll") && !strings.HasSuffix(lname, ".dylib") {
			continue
		}

		destPath := filepath.Join(destDir, name)
		if err := extractZipEntry(f, destPath); err != nil {
			logger(fmt.Sprintf(T("Uyarı: %s çıkarılamadı: %v", "Warning: failed to extract %s: %v"), name, err))
			continue
		}
		logger(fmt.Sprintf(T("  Çıkarıldı: %s", "  Extracted: %s"), name))
		extracted++
	}

	if extracted == 0 {
		return errors.New(T("zip içinde hiçbir binary bulunamadı", "no binary found inside the zip"))
	}
	return nil
}

func extractZipEntry(f *zip.File, dest string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()

	out, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, rc)
	return err
}

// ─── Linux/macOS: Compile from source ────────────────────────────────────────

func (i *Installer) installFromSource(ctx context.Context, logger func(string)) (string, error) {
	if err := i.CheckPrerequisites(); err != nil {
		return "", fmt.Errorf(T("gereksinimler eksik: %v. Lütfen çalıştırın: sudo apt install build-essential git cmake", "missing prerequisites: %v. Please run: sudo apt install build-essential git cmake"), err)
	}

	binDir := filepath.Join(i.BaseDir, "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return "", fmt.Errorf(T("bin dizini oluşturulamadı: %w", "failed to create bin directory: %w"), err)
	}

	workDir := filepath.Join(i.BaseDir, "tmp_llama")
	_ = os.RemoveAll(workDir)
	defer os.RemoveAll(workDir)

	logger(T("--- llama.cpp Kurulumu Başlatılıyor ---", "--- Starting llama.cpp Installation ---"))

	// 1. Clone
	logger(T("1/4 Depo klonlanıyor...", "1/4 Cloning repository..."))
	cloneCmd := exec.CommandContext(ctx, "git", "clone", "--depth", "1",
		"https://github.com/ggml-org/llama.cpp.git", workDir)
	if err := i.runCmdStream(cloneCmd, logger); err != nil {
		return "", fmt.Errorf(T("klonlama başarısız: %w", "clone failed: %w"), err)
	}

	// 2. Detect GPU & Configure CMake Flags
	logger(T("2/4 GPU algılanıyor...", "2/4 Detecting GPU..."))
	cmakeArgs := []string{"-B", "build"}
	gpuInfo := DetectGPU()
	if gpuInfo.Type == GPUTypeNVIDIA {
		if _, err := exec.LookPath("nvcc"); err == nil {
			logger(T("NVIDIA GPU + CUDA bulundu, CUDA etkinleştiriliyor...", "NVIDIA GPU + CUDA found, enabling CUDA..."))
			cmakeArgs = append(cmakeArgs, "-DGGML_CUDA=ON")
		} else {
			logger(T("NVIDIA GPU var ama nvcc yok — CPU sürümü derleniyor.", "NVIDIA GPU present but nvcc missing — building CPU version."))
		}
	} else if gpuInfo.Type == GPUTypeAMD {
		if _, err := exec.LookPath("hipcc"); err == nil {
			logger(T("AMD GPU + ROCm bulundu, HIP etkinleştiriliyor...", "AMD GPU + ROCm found, enabling HIP..."))
			cmakeArgs = append(cmakeArgs, "-DGGML_HIP=ON", "-DAMDGPU_TARGETS=gfx1030;gfx1100;gfx1101;gfx1102")
		} else {
			logger(T("AMD GPU var ama hipcc yok — CPU sürümü derleniyor.", "AMD GPU present but hipcc missing — building CPU version."))
		}
	} else {
		logger(T("Özel GPU bulunamadı — CPU sürümü derleniyor.", "No dedicated GPU found — building CPU version."))
	}

	// 3. CMake generate
	logger(fmt.Sprintf(T("3/4 Build dosyaları oluşturuluyor (cmake %s)...", "3/4 Generating build files (cmake %s)..."), strings.Join(cmakeArgs, " ")))
	cmakeGenCmd := exec.CommandContext(ctx, "cmake", cmakeArgs...)
	cmakeGenCmd.Dir = workDir
	if err := i.runCmdStream(cmakeGenCmd, logger); err != nil {
		return "", fmt.Errorf(T("cmake generate başarısız: %w", "cmake generate failed: %w"), err)
	}

	logger(T("Derleniyor (2-10 dakika sürebilir)...", "Compiling (may take 2-10 minutes)..."))
	cmakeBuildCmd := exec.CommandContext(ctx, "cmake", "--build", "build",
		"--config", "Release", "-j", "4", "--target", "llama-server")
	cmakeBuildCmd.Dir = workDir
	if err := i.runCmdStream(cmakeBuildCmd, logger); err != nil {
		return "", fmt.Errorf(T("cmake build başarısız: %w", "cmake build failed: %w"), err)
	}

	// 4. Copy binary and shared libraries
	logger(T("4/4 Kurulum tamamlanıyor...", "4/4 Finishing installation..."))
	binName := llamaServerBinary()
	compiledBin := filepath.Join(workDir, "build", "bin", binName)
	compiledLibDir := filepath.Join(workDir, "build", "bin")
	if _, err := os.Stat(compiledBin); err != nil {
		compiledBin = filepath.Join(workDir, "build", binName)
		compiledLibDir = filepath.Join(workDir, "build")
	}
	targetBin := filepath.Join(binDir, binName)
	if _, err := os.Stat(compiledBin); err != nil {
		return "", fmt.Errorf(T("derlenen binary bulunamadı: %s", "compiled binary not found: %s"), compiledBin)
	}
	if i.BeforeReplace != nil {
		if err := i.BeforeReplace(); err != nil {
			return "", err
		}
	}
	if err := copyFile(compiledBin, targetBin, 0755); err != nil {
		return "", fmt.Errorf(T("binary kopyalanamadı: %w", "failed to copy binary: %w"), err)
	}

	// Copy shared libraries
	var libFiles []string
	for _, dir := range []string{
		compiledLibDir,
		filepath.Join(compiledLibDir, "..", "lib"),
		filepath.Join(workDir, "build", "src"),
		filepath.Join(workDir, "build", "ggml", "src"),
	} {
		for _, pattern := range []string{"*.so*", "*.dylib"} {
			files, _ := filepath.Glob(filepath.Join(dir, pattern))
			libFiles = append(libFiles, files...)
		}
	}
	for _, soFile := range libFiles {
		info, err := os.Lstat(soFile)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(soFile)
			if err != nil {
				continue
			}
			soFile = resolved
		}
		dest := filepath.Join(binDir, filepath.Base(soFile))
		if err := copyFile(soFile, dest, 0755); err != nil {
			logger(fmt.Sprintf(T("Uyarı: %s kopyalanamadı: %v", "Warning: failed to copy %s: %v"), filepath.Base(soFile), err))
		} else {
			logger(fmt.Sprintf(T("Kütüphane kopyalandı: %s", "Library copied: %s"), filepath.Base(soFile)))
		}
	}

	logger(T("=== Kurulum Başarılı! ===", "=== Installation Successful! ==="))
	logger(fmt.Sprintf(T("Konum: %s", "Location: %s"), targetBin))
	return targetBin, nil
}

// runCmdStream executes a command and streams its output line by line to the logger.
func (i *Installer) runCmdStream(cmd *exec.Cmd, logger func(string)) error {
	stdoutR, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderrR, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer logx.Recover("installer/stdout scanner")
		scanner := bufio.NewScanner(stdoutR)
		for scanner.Scan() {
			logger(scanner.Text())
		}
	}()
	go func() {
		defer wg.Done()
		defer logx.Recover("installer/stderr scanner")
		scanner := bufio.NewScanner(stderrR)
		for scanner.Scan() {
			logger(scanner.Text())
		}
	}()
	err = cmd.Wait()
	wg.Wait()
	return err
}

// StreamToFrontend is a helper to wrap the Wails runtime emit.
func StreamToFrontend(ctx context.Context, line string) {
	logx.Info("INSTALL:", line)
}
