// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"memo/internal/components"
	"memo/internal/config"
	"memo/internal/llama"
	"memo/internal/updater"
)

type offlineTransport struct{}

func (offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("no route to host")
}

// newEngineApp is an App on a computer without any engine.
func newEngineApp(t *testing.T, s *site) *App {
	t.Helper()
	root := t.TempDir()
	t.Setenv("MEMO_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("PATH", "/usr/bin:/bin")
	config.ResetForTests()
	t.Cleanup(config.ResetForTests)
	cfg, err := config.Load(filepath.Join(root, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	a := compApp(t, s, "V4.6.0")
	cfg.Llama.EngineMode = "cpu"
	a.cfg = cfg
	a.llamaInstaller = llama.NewInstaller(config.DataDir())
	a.llamaInstaller.Transport = offlineTransport{}
	return a
}

func installAndWait(t *testing.T, a *App) llama.InstallStatus {
	t.Helper()
	if err := a.InstallLlamaServer(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the installation", func() bool { return !a.LlamaInstallStatus().Running })
	return a.LlamaInstallStatus()
}

// "Install engine" asked GitHub for a release that has no programs in it. Memo's
// own signed package comes first now, and leaves no path behind that would keep
// this engine in use for ever.
func TestInstallEngine_UsesMemosOwnPackage(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOARCH == "arm64" {
		t.Skip("uses a shell script as the engine, published for amd64")
	}
	s := newSite(t)
	publishLlama(t, s, engineArchive(t, "11456", "b11456"), "b11456")
	a := newEngineApp(t, s)
	a.cfg.Llama.BinaryPath = "/gone/llama-server"
	if a.CheckLlamaInstallation() {
		t.Skip("this computer has a llama-server of its own")
	}
	if st := installAndWait(t, a); st.Error != "" {
		t.Fatalf("status: %+v", st)
	}
	if !a.CheckLlamaInstallation() || a.cfg.Llama.BinaryPath != "" {
		t.Fatalf("installed = %v, path = %q", a.CheckLlamaInstallation(), a.cfg.Llama.BinaryPath)
	}
	inst := components.Detect(components.Llama, runtime.GOOS, "cpu", components.OverrideRoot(config.DataDir()), nil)
	if inst.Version != "b11456" {
		t.Fatalf("engine: %+v", inst)
	}
}

func TestInstallEngine_SaysWhyItFailed(t *testing.T) {
	s := newSite(t)
	s.beacon("V4.6.0", nil)
	a := newEngineApp(t, s)
	a.cfg.Llama.BinaryPath = "/mine/llama-server"
	st := installAndWait(t, a)
	if !strings.Contains(st.Error, "no internet") {
		t.Fatalf("status: %+v", st)
	}
	if a.cfg.Llama.BinaryPath != "/mine/llama-server" {
		t.Fatalf("a failed installation changed the path to %q", a.cfg.Llama.BinaryPath)
	}
	if a.update.running {
		t.Fatal("updates stay blocked")
	}
}

func TestDropFallbackEngine(t *testing.T) {
	a := newEngineApp(t, newSite(t))
	own := filepath.Join(config.DataPath("bin"), executable("llama-server"))
	set := func(path, by string) { a.cfg.Llama.BinaryPath, a.cfg.Llama.BinaryPathBy = path, by }

	set(own, "V4.5.0")
	a.dropFallbackEngine()
	if a.cfg.Llama.BinaryPath != own {
		t.Fatal("dropped the only engine there is")
	}

	engineTree(t, "b9441") // the next version of Memo brings its own again
	set("/home/me/llama.cpp/llama-server", "")
	a.dropFallbackEngine()
	if a.cfg.Llama.BinaryPath == "" {
		t.Fatal("dropped the path the person chose")
	}
	set(own, a.GetVersion())
	a.dropFallbackEngine()
	if a.cfg.Llama.BinaryPath != own {
		t.Fatal("dropped the engine this version had to install")
	}
	for _, by := range []string{"V4.5.0", ""} {
		set(own, by)
		a.dropFallbackEngine()
		if a.cfg.Llama.BinaryPath != "" || a.cfg.Llama.BinaryPathBy != "" {
			t.Fatalf("kept the engine of version %q", by)
		}
	}
}

func TestEnginePackageFor(t *testing.T) {
	files := map[string]updater.File{}
	for _, key := range []string{"linux/cpu", "linux/amd", "linux/cpu-arm64", "linux/nvidia"} {
		files[key] = updater.File{URL: key}
	}
	cases := []struct {
		goos, goarch, inUse string
		gpu                 llama.GPUType
		folder, url         string
	}{
		{"linux", "amd64", "", llama.GPUTypeCPU, "cpu", "linux/cpu"},
		{"linux", "amd64", "", llama.GPUTypeAMD, "cpu", "linux/cpu"}, // Vulkan drives it
		{"linux", "amd64", "", llama.GPUTypeNVIDIA, "nvidia", "linux/nvidia"},
		{"linux", "amd64", "amd", llama.GPUTypeAMD, "amd", "linux/amd"},
		{"linux", "arm64", "cpu", llama.GPUTypeCPU, "cpu", "linux/cpu-arm64"},
		{"windows", "amd64", "cpu", llama.GPUTypeCPU, "", ""},
	}
	for _, tc := range cases {
		folder, pkg, ok := enginePackageFor(files, tc.goos, tc.goarch, tc.inUse, tc.gpu)
		if folder != tc.folder || pkg.URL != tc.url || ok != (tc.folder != "") {
			t.Errorf("%+v: got %q %q %v", tc, folder, pkg.URL, ok)
		}
	}
}

// An ARM computer once got the engine for x86: it was downloaded, did not start
// and was taken back, every time.
func TestPackageKey(t *testing.T) {
	for _, tc := range [][4]string{
		{"linux", "amd64", "cpu", "linux/cpu"},
		{"linux", "arm64", "cpu", "linux/cpu-arm64"},
		{"linux", "arm64", "cpu-arm64", "linux/cpu-arm64"},
		{"linux", "arm64", "cliproxy", "linux/cliproxy-arm64"},
		{"darwin", "arm64", "cpu", "darwin/cpu"},
		{"windows", "amd64", "nvidia", "windows/nvidia"},
	} {
		if got := packageKey(tc[0], tc[1], tc[2]); got != tc[3] {
			t.Errorf("packageKey(%s, %s, %s) = %s, want %s", tc[0], tc[1], tc[2], got, tc[3])
		}
	}
}
