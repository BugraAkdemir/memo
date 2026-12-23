package llama

import (
	"bytes"
	"encoding/binary"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeMinimalGGUF writes a real (if tiny) GGUF file whose only metadata is
// general.architecture + "<arch>.context_length" — enough for
// internal/gguf.ContextLength (and therefore clampContextSize) to parse
// correctly, without depending on that package's own test helpers.
func writeMinimalGGUF(t *testing.T, path, arch string, ctxLen uint32) {
	t.Helper()
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint32(0x46554747)) // magic "GGUF"
	binary.Write(&buf, binary.LittleEndian, uint32(3))          // version
	binary.Write(&buf, binary.LittleEndian, uint64(0))          // tensor_count
	binary.Write(&buf, binary.LittleEndian, uint64(2))          // kv_count

	writeStr := func(s string) {
		binary.Write(&buf, binary.LittleEndian, uint64(len(s)))
		buf.WriteString(s)
	}
	writeStr("general.architecture")
	binary.Write(&buf, binary.LittleEndian, uint32(8)) // GGUF STRING type
	writeStr(arch)

	writeStr(arch + ".context_length")
	binary.Write(&buf, binary.LittleEndian, uint32(4)) // GGUF UINT32 type
	binary.Write(&buf, binary.LittleEndian, ctxLen)

	if err := os.WriteFile(path, buf.Bytes(), 0644); err != nil {
		t.Fatalf("write minimal gguf: %v", err)
	}
}

// TestClampContextSize_ClampsToModelsRealMax is the regression test for the
// local-model crash this fix targets: a requested ctx-size larger than what
// the model was actually trained for (previously accepted verbatim, all the
// way down to the --ctx-size flag passed to llama-server) must be clamped.
func TestClampContextSize_ClampsToModelsRealMax(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.gguf")
	writeMinimalGGUF(t, path, "llama", 131072)

	got := clampContextSize(path, 10_000_000)
	if got != 131072 {
		t.Errorf("clampContextSize(10000000) = %d, want clamped to 131072", got)
	}
}

// TestClampContextSize_LeavesInBoundsRequestUnchanged ensures a request
// that's already within the model's real max is passed through exactly,
// not silently rounded or altered.
func TestClampContextSize_LeavesInBoundsRequestUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "model.gguf")
	writeMinimalGGUF(t, path, "llama", 131072)

	got := clampContextSize(path, 8192)
	if got != 8192 {
		t.Errorf("clampContextSize(8192) = %d, want unchanged 8192", got)
	}
}

// TestClampContextSize_UnparseableFileLeavesValueUnchanged covers a file
// that isn't a valid GGUF at all (or an architecture this reader doesn't
// recognize a context_length key for) — there's nothing to clamp against,
// so the requested value must pass through rather than being zeroed or
// rejected.
func TestClampContextSize_UnparseableFileLeavesValueUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "not-a-model.gguf")
	if err := os.WriteFile(path, []byte("not a gguf file"), 0644); err != nil {
		t.Fatalf("write temp file: %v", err)
	}

	got := clampContextSize(path, 10_000_000)
	if got != 10_000_000 {
		t.Errorf("clampContextSize on an unparseable file = %d, want unchanged 10000000 (nothing to clamp against)", got)
	}
}

func TestGPUConstants(t *testing.T) {
	if GPUTypeNVIDIA != "nvidia" {
		t.Errorf("GPUTypeNVIDIA = %q, want nvidia", GPUTypeNVIDIA)
	}
	if GPUTypeAMD != "amd" {
		t.Errorf("GPUTypeAMD = %q, want amd", GPUTypeAMD)
	}
	if GPUTypeCPU != "cpu" {
		t.Errorf("GPUTypeCPU = %q, want cpu", GPUTypeCPU)
	}
}

func TestRecommendLayers(t *testing.T) {
	tests := []struct {
		vram int
		want int
	}{
		{0, 0},
		{1 * 1024, 8},    // 1 GB
		{4 * 1024, 12},   // 4 GB
		{6 * 1024, 20},   // 6 GB
		{8 * 1024, 33},   // 8 GB
		{12 * 1024, 48},  // 12 GB
		{16 * 1024, 80},  // 16 GB
		{24 * 1024, 999}, // 24 GB — offload everything
		{48 * 1024, 999}, // 48 GB
		{3 * 1024, 8},    // 3 GB
		{5 * 1024, 12},   // 5 GB
		{7 * 1024, 20},   // 7 GB
		{10 * 1024, 33},  // 10 GB
		{14 * 1024, 48},  // 14 GB
		{20 * 1024, 80},  // 20 GB
	}
	for _, tt := range tests {
		got := recommendLayers(tt.vram)
		if got != tt.want {
			t.Errorf("recommendLayers(%d) = %d, want %d", tt.vram, got, tt.want)
		}
	}
}

func TestAutoGPULayers(t *testing.T) {
	// autoGPULayers only os.Stat()s the model and reads fi.Size() — it never
	// opens the file. So the fake model is a SPARSE file: Truncate sets the
	// reported size with zero heap allocation and (on any modern fs) zero
	// disk blocks. The earlier `os.WriteFile(p, make([]byte, sizeMB<<20))`
	// actually allocated 2 GiB + 7 GiB byte slices and wrote them out —
	// under `go test -race` that drove the llama.test binary to ~11.6 GiB
	// RSS and tripped the OOM killer on a 16 GiB machine.
	writeModel := func(t *testing.T, sizeMB int64) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "model.gguf")
		f, err := os.Create(p)
		if err != nil {
			t.Fatalf("create fake model: %v", err)
		}
		defer f.Close()
		if err := f.Truncate(sizeMB << 20); err != nil {
			t.Fatalf("truncate fake model to %d MiB: %v", sizeMB, err)
		}
		return p
	}

	t.Run("model fits comfortably -> offload everything", func(t *testing.T) {
		// 2 GB model, 8 GB card: 2048*1.25 + 1024 = 3584 < 8192.
		got := autoGPULayers(writeModel(t, 2048), GPUInfo{VRAM: 8192, GPULayers: 33}, 8192)
		if got != 999 {
			t.Errorf("autoGPULayers = %d, want 999 (full offload)", got)
		}
	})

	t.Run("model does not fit -> fall back to the VRAM bucket", func(t *testing.T) {
		// 7 GB model, 8 GB card: 7168*1.25 + 1024 = 9984 > 8192.
		got := autoGPULayers(writeModel(t, 7168), GPUInfo{VRAM: 8192, GPULayers: 33}, 8192)
		if got != 33 {
			t.Errorf("autoGPULayers = %d, want 33 (bucket fallback)", got)
		}
	})

	t.Run("a long context window takes memory too", func(t *testing.T) {
		// 4 GB model, 8 GB card: 4096*1.25 + 1024 = 6144 fits, but with a
		// 32768-token window the conversation alone takes more than 7 GB.
		if got := autoGPULayers(writeModel(t, 4096), GPUInfo{VRAM: 8192, GPULayers: 33}, 8192); got != 999 {
			t.Errorf("autoGPULayers with 8192 tokens = %d, want 999", got)
		}
		if got := autoGPULayers(writeModel(t, 4096), GPUInfo{VRAM: 8192, GPULayers: 33}, 32768); got != 33 {
			t.Errorf("autoGPULayers with 32768 tokens = %d, want 33 (bucket fallback)", got)
		}
	})

	t.Run("graphics inside the processor get no layers", func(t *testing.T) {
		if got := autoGPULayers(writeModel(t, 2400), GPUInfo{Type: GPUTypeAMD, VRAM: 512, GPULayers: 8}, 8192); got != 0 {
			t.Errorf("autoGPULayers with 512 MB = %d, want 0", got)
		}
	})

	t.Run("an Apple computer cannot give all its memory to the model", func(t *testing.T) {
		mac := func(mb int) GPUInfo { return GPUInfo{Type: GPUTypeMetal, VRAM: mb, GPULayers: 999} }
		if got := autoGPULayers(writeModel(t, 2400), mac(8192), 4096); got != 999 {
			t.Errorf("2.4 GB model on an 8 GB Mac = %d, want 999", got)
		}
		if got := autoGPULayers(writeModel(t, 5000), mac(8192), 4096); got == 999 {
			t.Errorf("5 GB model on an 8 GB Mac = %d, want a partial offload", got)
		}
	})

	t.Run("no VRAM figure -> bucket, never a fit guess", func(t *testing.T) {
		got := autoGPULayers(writeModel(t, 1), GPUInfo{VRAM: 0, GPULayers: 0}, 8192)
		if got != 0 {
			t.Errorf("autoGPULayers = %d, want 0", got)
		}
	})

	t.Run("unreadable model path -> bucket", func(t *testing.T) {
		got := autoGPULayers("/no/such/model.gguf", GPUInfo{VRAM: 99999, GPULayers: 20}, 8192)
		if got != 20 {
			t.Errorf("autoGPULayers = %d, want 20 (bucket fallback)", got)
		}
	})
}

func TestReadSysfsFile(t *testing.T) {
	dir := t.TempDir()
	// Create a fake sysfs-like structure
	os.MkdirAll(filepath.Join(dir, "device"), 0755)
	os.WriteFile(filepath.Join(dir, "device", "vendor"), []byte("0x1002\n"), 0644)

	got, err := readSysfsFile(filepath.Join(dir, "device", "vendor"))
	if err != nil {
		t.Fatalf("readSysfsFile() error = %v", err)
	}
	if got != "0x1002" {
		t.Errorf("readSysfsFile() = %q, want 0x1002", got)
	}
}

func TestReadSysfsFileNoMatch(t *testing.T) {
	dir := t.TempDir()
	_, err := readSysfsFile(filepath.Join(dir, "nonexistent", "*"))
	if err == nil {
		t.Error("readSysfsFile() should error on no match")
	}
}

func TestDetectGPUForceCPU(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "data"), 0755)
	os.WriteFile(filepath.Join(dir, "data", ".force_cpu"), []byte{}, 0644)

	// Change to temp dir temporarily so DetectGPU picks up .force_cpu
	origDir, _ := os.Getwd()
	os.Chdir(dir)
	defer os.Chdir(origDir)

	info := DetectGPU()
	if info.Type != GPUTypeCPU {
		t.Errorf("GPU type = %q, want cpu (force)", info.Type)
	}
}

func TestGPUInfoStruct(t *testing.T) {
	info := GPUInfo{
		Type:        GPUTypeNVIDIA,
		Name:        "NVIDIA RTX 4090",
		VRAM:        24576,
		GPULayers:   999,
		Description: "NVIDIA RTX 4090 — 24576 MB VRAM",
	}
	if string(info.Type) != "nvidia" {
		t.Errorf("Type = %q", info.Type)
	}
	if info.VRAM != 24576 {
		t.Errorf("VRAM = %d", info.VRAM)
	}
	if info.GPULayers != 999 {
		t.Errorf("GPULayers = %d", info.GPULayers)
	}
}

func TestWithPrependedEnvPathReplacesExistingValue(t *testing.T) {
	env := []string{
		"HOME=/tmp/memo",
		"LD_LIBRARY_PATH=/old/lib:/another/lib",
	}

	got := withPrependedEnvPath(env, "LD_LIBRARY_PATH", "/memo/binaries/linux/cpu", false)

	if countEnvKey(got, "LD_LIBRARY_PATH", false) != 1 {
		t.Fatalf("LD_LIBRARY_PATH entries = %d, want 1: %#v", countEnvKey(got, "LD_LIBRARY_PATH", false), got)
	}
	value := envValue(t, got, "LD_LIBRARY_PATH", false)
	if !strings.HasPrefix(value, "/memo/binaries/linux/cpu"+string(os.PathListSeparator)) {
		t.Fatalf("LD_LIBRARY_PATH = %q, want binary dir first", value)
	}
}

func TestWithPrependedEnvPathRemovesDuplicateKeys(t *testing.T) {
	env := []string{
		"LD_LIBRARY_PATH=/first",
		"LD_LIBRARY_PATH=/second",
	}

	got := withPrependedEnvPath(env, "LD_LIBRARY_PATH", "/memo/bin", false)

	if countEnvKey(got, "LD_LIBRARY_PATH", false) != 1 {
		t.Fatalf("LD_LIBRARY_PATH entries = %d, want 1: %#v", countEnvKey(got, "LD_LIBRARY_PATH", false), got)
	}
	if value := envValue(t, got, "LD_LIBRARY_PATH", false); value != "/memo/bin"+string(os.PathListSeparator)+"/first" {
		t.Fatalf("LD_LIBRARY_PATH = %q", value)
	}
}

func TestWithPrependedEnvPathAppendsMissingPath(t *testing.T) {
	env := []string{"HOME=/tmp/memo"}

	got := withPrependedEnvPath(env, "LD_LIBRARY_PATH", "/memo/bin", false)

	if value := envValue(t, got, "LD_LIBRARY_PATH", false); value != "/memo/bin" {
		t.Fatalf("LD_LIBRARY_PATH = %q", value)
	}
}

// TestBinarySearchBasesFrom_IncludesParentOfExeDir is a regression test: the
// installed CLI binary lives at ~/.memo/bin/memo, one level deeper than the
// bundled binaries/ tree it ships next to (~/.memo/binaries/...). Before this
// fix, only "." and the exe's own directory were searched, so resolveBinary
// never found llama-server when running as the CLI — only the GUI/AppImage
// binary, which sits flush with binaries/, worked.
func TestBinarySearchBasesFrom_IncludesParentOfExeDir(t *testing.T) {
	exePath := filepath.Join("/home/user/.memo/bin", "memo")

	bases := binarySearchBasesFrom(exePath)

	wantExeDir := filepath.Join("/home/user/.memo/bin")
	wantParent := filepath.Join("/home/user/.memo")
	if !slices.Contains(bases, wantExeDir) {
		t.Errorf("bases = %v, want to contain exe dir %q", bases, wantExeDir)
	}
	if !slices.Contains(bases, wantParent) {
		t.Errorf("bases = %v, want to contain parent dir %q", bases, wantParent)
	}
}

func TestBinarySearchBasesFrom_PrefersExecutableOverWorkingDir(t *testing.T) {
	exePath := filepath.Join("/opt/Memo", "memo-backend")
	bases := binarySearchBasesFrom(exePath)
	wantExeDir := filepath.Join("/opt/Memo")
	exeIdx := slices.Index(bases, wantExeDir)
	cwdIdx := slices.Index(bases, ".")
	if exeIdx < 0 || cwdIdx < 0 || exeIdx >= cwdIdx {
		t.Fatalf("bases = %v; want exeDir (%q) before working dir \".\"", bases, wantExeDir)
	}
}

func TestLlamaServerCandidatesFor_DarwinPrefersArchSpecific(t *testing.T) {
	arm := llamaServerCandidatesFor("darwin", "arm64")
	if len(arm) < 2 || arm[0] != "llama-server-arm64" || arm[1] != "llama-server" {
		t.Fatalf("darwin/arm64 candidates = %v, want [llama-server-arm64 llama-server]", arm)
	}
	amd := llamaServerCandidatesFor("darwin", "amd64")
	if len(amd) < 2 || amd[0] != "llama-server-x64" || amd[1] != "llama-server" {
		t.Fatalf("darwin/amd64 candidates = %v, want [llama-server-x64 llama-server]", amd)
	}
}

func countEnvKey(env []string, key string, caseInsensitive bool) int {
	count := 0
	for _, entry := range env {
		entryKey, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if entryKey == key || (caseInsensitive && strings.EqualFold(entryKey, key)) {
			count++
		}
	}
	return count
}

func TestExtractModelName(t *testing.T) {
	tests := []struct {
		path string
		want string
	}{
		{path: "", want: ""},
		{path: "gemma-3-4b-it.gguf", want: "gemma-3-4b-it"},
		{path: "/data/models/Qwen2.5-7B-Instruct-Q4_K_M.gguf", want: "Qwen2.5-7B-Instruct-Q4_K_M"},
		// No .gguf suffix — nothing to trim, basename is returned as-is.
		{path: "/data/models/no-extension", want: "no-extension"},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			got := extractModelName(tt.path)
			if got != tt.want {
				t.Errorf("extractModelName(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestFindMmproj(t *testing.T) {
	t.Run("finds a sibling mmproj gguf file", func(t *testing.T) {
		dir := t.TempDir()
		modelPath := filepath.Join(dir, "gemma-3-4b.gguf")
		mmprojPath := filepath.Join(dir, "mmproj-gemma-3-4b.gguf")
		for _, p := range []string{modelPath, mmprojPath} {
			if err := os.WriteFile(p, []byte("fake"), 0o644); err != nil {
				t.Fatalf("WriteFile(%s): %v", p, err)
			}
		}

		got := findMmproj(modelPath)
		if got != mmprojPath {
			t.Errorf("findMmproj = %q, want %q", got, mmprojPath)
		}
	})

	t.Run("ignores a same-named file that isn't a gguf", func(t *testing.T) {
		dir := t.TempDir()
		modelPath := filepath.Join(dir, "model.gguf")
		if err := os.WriteFile(modelPath, []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "mmproj-notes.txt"), []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}

		if got := findMmproj(modelPath); got != "" {
			t.Errorf("findMmproj = %q, want empty (no matching .gguf)", got)
		}
	})

	t.Run("returns empty when the directory has no projector file", func(t *testing.T) {
		dir := t.TempDir()
		modelPath := filepath.Join(dir, "model.gguf")
		if err := os.WriteFile(modelPath, []byte("fake"), 0o644); err != nil {
			t.Fatal(err)
		}

		if got := findMmproj(modelPath); got != "" {
			t.Errorf("findMmproj = %q, want empty", got)
		}
	})

	t.Run("returns empty for a directory that doesn't exist", func(t *testing.T) {
		if got := findMmproj(filepath.Join(t.TempDir(), "missing", "model.gguf")); got != "" {
			t.Errorf("findMmproj = %q, want empty", got)
		}
	})
}

func envValue(t *testing.T, env []string, key string, caseInsensitive bool) string {
	t.Helper()
	for _, entry := range env {
		entryKey, entryValue, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if entryKey == key || (caseInsensitive && strings.EqualFold(entryKey, key)) {
			return entryValue
		}
	}
	t.Fatalf("%s not found in %#v", key, env)
	return ""
}

func TestIsolatedServerNeverOwnsAnUntrackedPort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"data":[]}`)) }))
	defer srv.Close()
	addr := srv.Listener.Addr().(*net.TCPAddr)
	private := NewIsolatedServer(addr.Port, 8192)
	if private.GetStatus().Running {
		t.Fatal("private server adopted an unrelated process")
	}
	if err := private.Stop(); err != nil {
		t.Fatal(err)
	}
	resp, err := srv.Client().Get(srv.URL)
	if err != nil {
		t.Fatalf("untracked listener was stopped: %v", err)
	}
	resp.Body.Close()
}

func TestFindMmprojPrefersModelSpecificDirectory(t *testing.T) {
	dir := t.TempDir()
	model := filepath.Join(dir, "model.gguf")
	if err := os.MkdirAll(model+".mmproj", 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mmproj-unrelated.gguf"), []byte("wrong"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := findMmproj(model); got != "" {
		t.Fatalf("fell back to unrelated projector: %s", got)
	}
	wanted := filepath.Join(model+".mmproj", "mmproj.gguf")
	if err := os.WriteFile(wanted, []byte("correct"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := findMmproj(model); got != wanted {
		t.Fatalf("got %s want %s", got, wanted)
	}
}

func TestIsGPUStartupFailure(t *testing.T) {
	cases := []struct {
		name string
		log  string
		want bool
	}{
		{"empty", "", false},
		{"vulkan device lost", "radv/amdgpu: Not enough memory for command submission.\n0.14.286.112 E ggml_vulkan: device lost on Vulkan0\n0.15.119.818 E llama_model_load: error loading model: vk::Queue::submit: ErrorDeviceLost", true},
		{"cuda oom", "ggml_cuda: cudaMalloc failed: out of memory", true},
		{"vulkan out of memory", "vk::Device::allocateMemory: ErrorOutOfDeviceMemory", true},
		{"gpu buffer too large", "llama_model_load: error loading model: unable to allocate Vulkan0 buffer", true},
		{"main memory too small", "llama_model_load: error loading model: unable to allocate CPU buffer", false},
		{"missing model file", "error: failed to open model file: no such file", false},
	}
	for _, tc := range cases {
		if got := IsGPUStartupFailure(tc.log); got != tc.want {
			t.Errorf("%s: IsGPUStartupFailure = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestServerStartupFailureTail(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "llama-8081.log")
	old := "previous run ok\n"
	if err := os.WriteFile(logPath, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	srv := &Server{
		logPath:        logPath,
		logStartOffset: int64(len(old)),
	}
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("radv/amdgpu: Not enough memory for command submission.\nE ggml_vulkan: device lost on Vulkan0\n")
	_ = f.Close()

	tail := srv.StartupFailureTail()
	if strings.Contains(tail, "previous run ok") {
		t.Fatalf("tail leaked earlier run: %q", tail)
	}
	if !IsGPUStartupFailure(tail) {
		t.Fatalf("expected GPU failure in tail, got %q", tail)
	}
}

// The engine prints pages before it gives the reason; the reason is what counts.
func TestServerStartupFailureTail_IsTheEndOfTheLog(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "llama-8081.log")
	body := strings.Repeat("llama_model_loader: - kv  17: some.metadata = 1\n", 1000) +
		"E ggml_vulkan: device lost on Vulkan0\n"
	if err := os.WriteFile(logPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tail := (&Server{logPath: logPath}).StartupFailureTail()
	if len(tail) > 8192 {
		t.Errorf("tail is %d bytes, want at most 8192", len(tail))
	}
	if !IsGPUStartupFailure(tail) {
		t.Error("the last line of the log is missing from the tail")
	}
}

func TestAutoFlavorOrder(t *testing.T) {
	cases := []struct {
		goos string
		gpu  GPUType
		want string
	}{
		{"windows", GPUTypeNVIDIA, "nvidia,amd,cpu"},
		{"windows", GPUTypeAMD, "amd,cpu,nvidia"},
		{"windows", GPUTypeCPU, "cpu,amd,nvidia"},
		{"darwin", GPUTypeMetal, "metal,cpu,amd,nvidia"},
		{"darwin", GPUTypeCPU, "cpu,amd,nvidia"},
		{"linux", GPUTypeNVIDIA, "nvidia,amd,cpu"},
		{"linux", GPUTypeAMD, "amd,nvidia,cpu"},
		{"linux", GPUTypeCPU, "amd,nvidia,cpu"},
	}
	for _, tc := range cases {
		got := strings.Join(autoFlavorOrder(tc.goos, tc.gpu), ",")
		if got != tc.want {
			t.Errorf("autoFlavorOrder(%q, %q) = %s, want %s", tc.goos, tc.gpu, got, tc.want)
		}
	}
}
