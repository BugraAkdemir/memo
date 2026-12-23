package llama

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCopyFile(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.bin")
	dst := filepath.Join(dir, "nested", "dest.bin")
	content := []byte("fake llama-server binary contents")

	if err := os.WriteFile(src, content, 0o644); err != nil {
		t.Fatalf("WriteFile(src): %v", err)
	}
	// copyFile doesn't create the destination directory itself — matches how
	// its only caller (extractFile) always mkdirs the parent first.
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if err := copyFile(src, dst, 0o755); err != nil {
		t.Fatalf("copyFile: %v", err)
	}

	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("ReadFile(dst): %v", err)
	}
	if string(got) != string(content) {
		t.Errorf("copied content = %q, want %q", got, content)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(dst)
		if err != nil {
			t.Fatalf("Stat(dst): %v", err)
		}
		if info.Mode().Perm() != 0o755 {
			t.Errorf("dest permissions = %v, want 0755", info.Mode().Perm())
		}
	}
}

func TestCopyFile_MissingSource(t *testing.T) {
	dir := t.TempDir()
	err := copyFile(filepath.Join(dir, "does-not-exist"), filepath.Join(dir, "dest"), 0o644)
	if err == nil {
		t.Fatal("expected an error copying a nonexistent source file")
	}
}

// A Mac engine without its .dylib files does not start.
func TestExtract_KeepsTheLibrariesOfAMacEngine(t *testing.T) {
	names := []string{"build/bin/llama-server", "build/bin/libllama.dylib", "build/bin/libggml-metal.dylib"}
	var zipped, tarred bytes.Buffer
	zw := zip.NewWriter(&zipped)
	gz := gzip.NewWriter(&tarred)
	tw := tar.NewWriter(gz)
	for _, name := range append([]string{"build/bin/README.md"}, names...) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []io.Closer{zw, tw, gz} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name    string
		data    []byte
		extract func(string, string, func(string)) error
	}{{"e.zip", zipped.Bytes(), extractZipToBin}, {"e.tar.gz", tarred.Bytes(), extractTarGzToBin}} {
		dir := t.TempDir()
		archive := filepath.Join(t.TempDir(), tc.name)
		if err := os.WriteFile(archive, tc.data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := tc.extract(archive, dir, func(string) {}); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		for _, name := range names {
			if _, err := os.Stat(filepath.Join(dir, filepath.Base(name))); err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
		}
	}
}

func TestHasGPUSupport(t *testing.T) {
	t.Run("CPU always reports supported regardless of installed files", func(t *testing.T) {
		if !HasGPUSupport(filepath.Join(t.TempDir(), "llama-server"), GPUTypeCPU) {
			t.Error("expected GPUTypeCPU to always return true")
		}
	})

	t.Run("finds a matching nvidia backend library", func(t *testing.T) {
		dir := t.TempDir()
		binPath := filepath.Join(dir, "llama-server")
		if err := os.WriteFile(filepath.Join(dir, "libggml-cuda.so"), []byte{}, 0o644); err != nil {
			t.Fatal(err)
		}
		if !HasGPUSupport(binPath, GPUTypeNVIDIA) {
			t.Error("expected libggml-cuda.so to satisfy NVIDIA GPU support")
		}
	})

	t.Run("does not match an unrelated dynamic library", func(t *testing.T) {
		dir := t.TempDir()
		binPath := filepath.Join(dir, "llama-server")
		if err := os.WriteFile(filepath.Join(dir, "libc.so.6"), []byte{}, 0o644); err != nil {
			t.Fatal(err)
		}
		if HasGPUSupport(binPath, GPUTypeNVIDIA) {
			t.Error("expected an unrelated .so to NOT satisfy NVIDIA GPU support")
		}
	})

	t.Run("returns false when the binary's directory doesn't exist", func(t *testing.T) {
		binPath := filepath.Join(t.TempDir(), "missing-dir", "llama-server")
		if HasGPUSupport(binPath, GPUTypeNVIDIA) {
			t.Error("expected false when the directory can't be read")
		}
	})
}

func TestIsInstalled_ConfiguredPathExists(t *testing.T) {
	dir := t.TempDir()
	binPath := filepath.Join(dir, "llama-server")
	if err := os.WriteFile(binPath, []byte("fake binary"), 0o755); err != nil {
		t.Fatal(err)
	}

	i := NewInstaller(dir)
	if !i.IsInstalled(binPath) {
		t.Error("expected IsInstalled to be true for a configured path that exists on disk")
	}
}

func TestPickBestAsset(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("pickBestAsset's preference table is asserted here for linux/amd64 only")
	}

	t.Run("prefers the CUDA build for an NVIDIA GPU", func(t *testing.T) {
		assets := []githubAsset{
			{Name: "llama-b1-bin-ubuntu-x64.zip"},             // wrong extension for linux (zip, not tar.gz)
			{Name: "llama-b1-bin-macos-arm64.tar.gz"},         // wrong platform
			{Name: "llama-b1-bin-ubuntu-cuda-12.4-x64.tar.gz"}, // best match for NVIDIA
			{Name: "llama-b1-bin-ubuntu-x64.tar.gz"},          // plain CPU build
		}
		got, err := pickBestAsset(assets, GPUInfo{Type: GPUTypeNVIDIA})
		if err != nil {
			t.Fatalf("pickBestAsset: %v", err)
		}
		if got.Name != "llama-b1-bin-ubuntu-cuda-12.4-x64.tar.gz" {
			t.Errorf("got %q, want the cuda build", got.Name)
		}
	})

	t.Run("falls back to the plain build for CPU when no GPU variant is present", func(t *testing.T) {
		assets := []githubAsset{
			{Name: "llama-b1-bin-macos-arm64.tar.gz"}, // wrong platform
			{Name: "llama-b1-bin-ubuntu-x64.tar.gz"},  // only linux asset available
		}
		got, err := pickBestAsset(assets, GPUInfo{Type: GPUTypeCPU})
		if err != nil {
			t.Fatalf("pickBestAsset: %v", err)
		}
		if got.Name != "llama-b1-bin-ubuntu-x64.tar.gz" {
			t.Errorf("got %q, want the plain ubuntu build", got.Name)
		}
	})

	t.Run("errors when nothing matches this platform", func(t *testing.T) {
		onlyWindows := []githubAsset{{Name: "llama-b1-bin-win-cuda-x64.zip"}}
		if _, err := pickBestAsset(onlyWindows, GPUInfo{Type: GPUTypeNVIDIA}); err == nil {
			t.Error("expected an error when no asset matches the current platform")
		}
	})
}

// The packages of a real release (b13368).
var realAssets = []string{
	"cudart-llama-b13368-bin-ubuntu-cuda-12.8-x64.tar.gz",
	"cudart-llama-bin-win-cuda-12.4-x64.zip",
	"cudart-llama-bin-win-cuda-13.5-x64.zip",
	"llama-b13368-bin-android-arm64.tar.gz",
	"llama-b13368-bin-macos-arm64.tar.gz",
	"llama-b13368-bin-ubuntu-arm64.tar.gz",
	"llama-b13368-bin-ubuntu-cuda-12.8-x64.tar.gz",
	"llama-b13368-bin-ubuntu-rocm-10.0-x64.tar.gz",
	"llama-b13368-bin-ubuntu-s390x.tar.gz",
	"llama-b13368-bin-ubuntu-vulkan-x64.tar.gz",
	"llama-b13368-bin-ubuntu-x64.tar.gz",
	"llama-b13368-bin-win-cpu-arm64.zip",
	"llama-b13368-bin-win-cpu-x64.zip",
	"llama-b13368-bin-win-cuda-12.4-x64.zip",
	"llama-b13368-bin-win-cuda-13.5-x64.zip",
	"llama-b13368-bin-win-vulkan-x64.zip",
	"llama-b13368-ui.tar.gz",
	"llama-b13368-xcframework.zip",
}

func TestPickAssetFor_ARealRelease(t *testing.T) {
	var assets []githubAsset
	for _, name := range realAssets {
		assets = append(assets, githubAsset{Name: name})
	}
	cases := []struct {
		goos, goarch string
		gpu          GPUType
		want, extra  string
	}{
		{"linux", "amd64", GPUTypeCPU, "llama-b13368-bin-ubuntu-x64.tar.gz", ""},
		{"linux", "amd64", GPUTypeAMD, "llama-b13368-bin-ubuntu-vulkan-x64.tar.gz", ""},
		{"linux", "amd64", GPUTypeNVIDIA, "llama-b13368-bin-ubuntu-cuda-12.8-x64.tar.gz", "cudart-llama-b13368-bin-ubuntu-cuda-12.8-x64.tar.gz"},
		{"linux", "arm64", GPUTypeCPU, "llama-b13368-bin-ubuntu-arm64.tar.gz", ""},
		{"windows", "amd64", GPUTypeCPU, "llama-b13368-bin-win-cpu-x64.zip", ""},
		{"windows", "amd64", GPUTypeNVIDIA, "llama-b13368-bin-win-cuda-12.4-x64.zip", "cudart-llama-bin-win-cuda-12.4-x64.zip"},
		{"darwin", "arm64", GPUTypeMetal, "llama-b13368-bin-macos-arm64.tar.gz", ""},
		{"darwin", "amd64", GPUTypeCPU, "", ""}, // never the package of another processor
	}
	for _, tc := range cases {
		got, err := pickAssetFor(assets, tc.gpu, tc.goos, tc.goarch)
		if got.Name != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%s/%s %s: got %q, %v; want %q", tc.goos, tc.goarch, tc.gpu, got.Name, err, tc.want)
			continue
		}
		extra := ""
		if with := runtimeAssets(assets, got); len(with) > 0 {
			extra = with[0].Name
		}
		if extra != tc.extra {
			t.Errorf("%s/%s %s: with %q, want %q", tc.goos, tc.goarch, tc.gpu, extra, tc.extra)
		}
	}
}

// fakeGitHub answers by URL.
type fakeGitHub map[string][]byte

func (g fakeGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	body, ok := g[r.URL.String()]
	code := http.StatusOK
	if !ok {
		code = http.StatusNotFound
	}
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
}

// llama.cpp's newest release only names the build that holds the programs, so
// "install engine" found nothing to install.
func TestInstall_FollowsTheStableReleaseToItsBuild(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("uses a shell script as the engine, packed for linux/amd64")
	}
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"build/bin/llama-server":   "#!/bin/sh\necho version: 13368\n",
		"build/bin/libllama.dylib": "library",
		"build/bin/README":         "not needed",
	} {
		_ = tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.Close()
	_ = gz.Close()
	sum := sha256.Sum256(archive.Bytes())

	const at = "https://github.com/dl/"
	const pkg = "llama-b13368-bin-ubuntu-x64.tar.gz"
	hub := fakeGitHub{
		llamaReleases + "latest":      []byte(`{"tag_name":"v1.2.0","assets":[{"name":"nightly-tag.txt","browser_download_url":"` + at + `tag"}]}`),
		at + "tag":                    []byte("b13368\n"),
		llamaReleases + "tags/b13368": []byte(fmt.Sprintf(`{"tag_name":"b13368","assets":[{"name":%q,"browser_download_url":%q,"size":%d,"digest":"sha256:%x"}]}`, pkg, at+pkg, archive.Len(), sum)),
		at + pkg:                      archive.Bytes(),
	}
	base := t.TempDir()
	stopped := 0
	i := NewInstaller(base)
	i.Transport = hub
	i.BeforeReplace = func() error { stopped++; return nil }
	path, err := i.Install(context.Background(), func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(base, "bin", "llama-server") || stopped != 1 {
		t.Fatalf("path %q, engine stopped %d times", path, stopped)
	}
	entries, _ := os.ReadDir(filepath.Join(base, "bin"))
	if len(entries) != 2 {
		t.Fatalf("installed files: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(base, "engine-download")); !os.IsNotExist(err) {
		t.Fatal("the download was left behind")
	}
}
