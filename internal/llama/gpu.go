package llama

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"memo/internal/logx"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf16"

	"memo/internal/config"
)

// GPUType represents the detected GPU vendor.
type GPUType string

const (
	GPUTypeNVIDIA GPUType = "nvidia"
	GPUTypeAMD    GPUType = "amd"
	GPUTypeMetal  GPUType = "metal"
	GPUTypeCPU    GPUType = "cpu"
)

// GPUInfo holds detected GPU information.
type GPUInfo struct {
	Type        GPUType `json:"type"`
	Name        string  `json:"name"`
	VRAM        int     `json:"vram_mb"`            // Total VRAM in MB
	GPULayers   int     `json:"recommended_layers"` // Recommended n_gpu_layers
	Description string  `json:"description"`
	RAMTotalMb  int     `json:"ram_total_mb"` // Total system RAM in MB (0 if unknown)
}

// SystemRAMMb returns the computer's memory in MB, 0 when it is not known.
func SystemRAMMb() int { return systemRAMMb() }

// DetectGPU probes the system for available GPU acceleration and system RAM.
func DetectGPU() GPUInfo {
	info := detectGPUInner()
	info.RAMTotalMb = systemRAMMb()
	return info
}

// detectGPUInner probes for GPU acceleration only.
// Priority: NVIDIA (CUDA) → AMD (ROCm) → Apple Silicon (Metal) → CPU fallback.
func detectGPUInner() GPUInfo {
	// Check for manual CPU override
	if _, err := os.Stat(config.DataPath(".force_cpu")); err == nil {
		return GPUInfo{
			Type:        GPUTypeCPU,
			Name:        "CPU (Zorunlu)",
			VRAM:        0,
			GPULayers:   0,
			Description: "Manual override via .force_cpu file",
		}
	}

	if info, ok := detectNVIDIA(); ok {
		return info
	}
	if info, ok := detectAMD(); ok {
		return info
	}
	if info, ok := detectAppleSilicon(); ok {
		return info
	}
	return GPUInfo{
		Type:      GPUTypeCPU,
		Name:      "CPU",
		VRAM:      0,
		GPULayers: 0,
		Description: "No GPU detected — CPU inference mode. If this machine has a GPU, " +
			"check that nvidia-smi (NVIDIA) or rocm-smi (AMD) is on PATH, or set " +
			"llama.engine_mode explicitly in config.yaml.",
	}
}

// ─── NVIDIA Detection ────────────────────────────────────────────

func detectNVIDIA() (GPUInfo, bool) {
	// Check if nvidia-smi exists (also check common Windows paths)
	nvidiaSmi := "nvidia-smi"
	if runtime.GOOS == "windows" {
		systemRoot := os.Getenv("SystemRoot")
		if systemRoot == "" {
			systemRoot = `C:\Windows`
		}
		winPaths := []string{
			`C:\Program Files\NVIDIA Corporation\NVSMI\nvidia-smi.exe`,
			`C:\Program Files\NVIDIA Corporation\NVSMI\nvidia-smi`,
			filepath.Join(systemRoot, "System32", "nvidia-smi.exe"),
		}
		for _, p := range winPaths {
			if _, err := os.Stat(p); err == nil {
				nvidiaSmi = p
				break
			}
		}
	}
	_, err := exec.LookPath(nvidiaSmi)
	if err != nil {
		logx.Printf("GPU: nvidia-smi not found: %v", err)
		return GPUInfo{}, false
	}

	// Get GPU name
	nameOut, err := exec.Command(nvidiaSmi, "--query-gpu=name", "--format=csv,noheader,nounits").Output()
	if err != nil {
		logx.Printf("GPU: nvidia-smi name query failed: %v", err)
		return GPUInfo{}, false
	}
	name := strings.TrimSpace(strings.Split(string(nameOut), "\n")[0])

	// Get total VRAM in MiB
	vramOut, err := exec.Command(nvidiaSmi, "--query-gpu=memory.total", "--format=csv,noheader,nounits").Output()
	if err != nil {
		logx.Printf("GPU: nvidia-smi VRAM query failed: %v", err)
		return GPUInfo{}, false
	}
	vramStr := strings.TrimSpace(strings.Split(string(vramOut), "\n")[0])
	vram, err := strconv.Atoi(vramStr)
	if err != nil {
		logx.Printf("GPU: failed to parse VRAM value %q: %v", vramStr, err)
		vram = 0
	}

	layers := recommendLayers(vram)

	logx.Printf("GPU detected: NVIDIA %s (%d MB VRAM, recommending %d layers)", name, vram, layers)

	return GPUInfo{
		Type:        GPUTypeNVIDIA,
		Name:        fmt.Sprintf("NVIDIA %s", name),
		VRAM:        vram,
		GPULayers:   layers,
		Description: fmt.Sprintf("NVIDIA %s — %d MB VRAM — CUDA acceleration", name, vram),
	}, true
}

// ─── AMD Detection ───────────────────────────────────────────────

func detectAMD() (GPUInfo, bool) {
	// Windows: use WMI via PowerShell to detect AMD GPUs
	if runtime.GOOS == "windows" {
		if info, ok := detectAMDWindows(); ok {
			return info, true
		}
		return GPUInfo{}, false
	}

	// Check for rocm-smi (ROCm)
	_, err := exec.LookPath("rocm-smi")
	if err != nil {
		// Fallback: check /sys/class/drm for AMD GPU
		return detectAMDSysfs()
	}

	// Parse GPU name — look specifically for "Card Series:" which is the
	// human-readable model name in all known rocm-smi versions.
	name := "AMD GPU"
	nameOut, err := exec.Command("rocm-smi", "--showproductname").Output()
	if err != nil {
		logx.Printf("GPU: rocm-smi --showproductname failed: %v", err)
		return GPUInfo{}, false
	}
	for _, line := range strings.Split(string(nameOut), "\n") {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "Card Series:") {
			// Format: "GPU[0]          : Card Series: Navi 21 GL XL [Radeon PRO W6800]"
			// Use LastIndex to skip the "GPU[0] :" prefix colon.
			if idx := strings.LastIndex(line, ":"); idx != -1 {
				if candidate := strings.TrimSpace(line[idx+1:]); candidate != "" {
					name = candidate
					break
				}
			}
		}
	}

	// Parse VRAM — rocm-smi reports bytes, not MB.
	// Expected line: "GPU[0]          : VRAM Total Memory (B): 8589934592"
	vram := 0
	vramOut, err := exec.Command("rocm-smi", "--showmeminfo", "vram").Output()
	if err == nil {
		for _, line := range strings.Split(string(vramOut), "\n") {
			if strings.Contains(line, "VRAM Total Memory (B):") {
				// Split on ":" keeping at most 3 parts to handle the GPU[0] prefix.
				parts := strings.SplitN(line, ":", 3)
				if len(parts) == 3 {
					if v, err := strconv.ParseUint(strings.TrimSpace(parts[2]), 10, 64); err == nil {
						vram = int(v / (1024 * 1024)) // bytes → MB
						break
					}
				}
			}
		}
	}

	layers := recommendLayers(vram)
	logx.Printf("GPU detected: AMD %s (%d MB VRAM, recommending %d layers)", name, vram, layers)

	return GPUInfo{
		Type:        GPUTypeAMD,
		Name:        name,
		VRAM:        vram,
		GPULayers:   layers,
		Description: fmt.Sprintf("%s — %d MB VRAM — ROCm acceleration", name, vram),
	}, true
}

// ─── Windows AMD Detection ──────────────────────────────────────────

// windowsGPUQuery lists the display adapters Windows has now (wmi) and what the
// drivers wrote down about their memory (registry), as JSON.
//
// It runs in Windows PowerShell 5.1, the one every Windows has: nothing newer may
// be used (ConvertTo-Csv -NoHeader is PowerShell 7 only, which is why Radeon cards
// were never found). AdapterRAM is a 32-bit figure and stops at 4 GB, so the
// driver's own 64-bit figure is read as well.
const windowsGPUQuery = `$ErrorActionPreference = 'SilentlyContinue'
$wmi = @(Get-CimInstance Win32_VideoController | ForEach-Object {
  [pscustomobject]@{ name = [string]$_.Name; bytes = [uint64]$_.AdapterRAM } })
$key = 'HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\0*'
$registry = @(Get-ItemProperty $key | Where-Object { $_.DriverDesc } | ForEach-Object {
  $size = $_.'HardwareInformation.qwMemorySize'
  if ($size -is [byte[]]) { $size = [BitConverter]::ToUInt64($size, 0) }
  [pscustomobject]@{ name = [string]$_.DriverDesc; bytes = [uint64]$size } })
ConvertTo-Json -Compress -Depth 4 -InputObject @{ wmi = $wmi; registry = $registry }`

// windowsGPUTimeout bounds the query; a cold PowerShell takes a few seconds.
const windowsGPUTimeout = 8 * time.Second

// windowsAMD caches a card that was found: cards do not come and go while Memo
// runs, and every query starts a PowerShell.
var windowsAMD atomic.Pointer[GPUInfo]

func detectAMDWindows() (GPUInfo, bool) {
	if found := windowsAMD.Load(); found != nil {
		return *found, true
	}
	ctx, cancel := context.WithTimeout(context.Background(), windowsGPUTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-EncodedCommand", encodePowerShell(windowsGPUQuery))
	hideConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		logx.Printf("GPU: PowerShell display adapter query failed: %v", err)
		return GPUInfo{}, false
	}
	name, vram, ok := parseWindowsAMD(out)
	if !ok {
		return GPUInfo{}, false
	}
	layers := recommendLayers(vram)
	logx.Printf("GPU detected: AMD %s (%d MB VRAM, recommending %d layers)", name, vram, layers)
	info := GPUInfo{
		Type:        GPUTypeAMD,
		Name:        name,
		VRAM:        vram,
		GPULayers:   layers,
		Description: fmt.Sprintf("%s — %d MB VRAM — DirectML/Vulkan acceleration", name, vram),
	}
	windowsAMD.Store(&info)
	return info, true
}

// encodePowerShell is the form -EncodedCommand takes (base64 of UTF-16LE): the
// script arrives as written, without any quoting on the way.
func encodePowerShell(script string) string {
	units := utf16.Encode([]rune(script))
	raw := make([]byte, 0, len(units)*2)
	for _, u := range units {
		raw = append(raw, byte(u), byte(u>>8))
	}
	return base64.StdEncoding.EncodeToString(raw)
}

// windowsAdapter is one display adapter in windowsGPUQuery's output.
type windowsAdapter struct {
	Name  string `json:"name"`
	Bytes uint64 `json:"bytes"`
}

// windowsAdapters reads a list the way PowerShell 5.1 may write it: an array, a
// lone object, or an array wrapped in {"value": [...], "Count": n}.
type windowsAdapters []windowsAdapter

func (l *windowsAdapters) UnmarshalJSON(data []byte) error {
	var list []windowsAdapter
	if err := json.Unmarshal(data, &list); err == nil {
		*l = list
		return nil
	}
	var one struct {
		windowsAdapter
		Value []windowsAdapter `json:"value"`
	}
	if err := json.Unmarshal(data, &one); err != nil {
		return err
	}
	*l = one.Value
	if one.Name != "" {
		*l = append(*l, one.windowsAdapter)
	}
	return nil
}

// parseWindowsAMD picks the AMD card with the most memory from windowsGPUQuery's
// output: a PC with a Radeon card usually has a Radeon in the processor as well.
// Only adapters Windows has now count; the registry also remembers removed cards
// and is asked for the memory alone.
func parseWindowsAMD(out []byte) (name string, vramMB int, ok bool) {
	var found struct {
		WMI      windowsAdapters `json:"wmi"`
		Registry windowsAdapters `json:"registry"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(out), &found); err != nil {
		logx.Printf("GPU: display adapter list could not be read: %v", err)
		return "", 0, false
	}
	for _, a := range found.WMI {
		lower := strings.ToLower(a.Name)
		if !strings.Contains(lower, "amd") && !strings.Contains(lower, "radeon") &&
			!strings.Contains(lower, "advanced micro devices") {
			continue
		}
		size := a.Bytes
		for _, r := range found.Registry {
			if strings.EqualFold(strings.TrimSpace(r.Name), strings.TrimSpace(a.Name)) && r.Bytes > size {
				size = r.Bytes
			}
		}
		if mb := int(size / (1024 * 1024)); !ok || mb > vramMB {
			name, vramMB, ok = strings.TrimSpace(a.Name), mb, true
		}
	}
	return name, vramMB, ok
}

// readSysfsFile reads the first matching sysfs file via a glob pattern.
func readSysfsFile(pattern string) (string, error) {
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		return "", fmt.Errorf("no match for %s", pattern)
	}
	data, err := os.ReadFile(matches[0])
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// detectAMDLspci tries to detect AMD GPUs via lspci (works in most containers).
func detectAMDLspci() (GPUInfo, bool) {
	out, err := exec.Command("lspci").Output()
	if err != nil {
		return GPUInfo{}, false
	}
	for _, line := range strings.Split(string(out), "\n") {
		// Look for AMD/ATI VGA or 3D controller
		if !strings.Contains(line, "AMD") && !strings.Contains(line, "ATI") && !strings.Contains(line, "Advanced Micro Devices") {
			continue
		}
		if !strings.Contains(line, "VGA") && !strings.Contains(line, "3D") {
			continue
		}
		name := strings.TrimSpace(line)
		// Try to get VRAM from sysfs
		vram := 0
		matches, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
		if len(matches) > 0 {
			if data, err := os.ReadFile(matches[0]); err == nil {
				logx.Printf("GPU: lspci found AMD: %s", name)
				if v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil {
					vram = int(v / (1024 * 1024)) // bytes → MB
				}
			}
		}
		if vram <= 0 {
			logx.Printf("GPU: lspci found AMD: %s (VRAM unknown)", name)
		}
		layers := recommendLayers(vram)
		return GPUInfo{
			Type:        GPUTypeAMD,
			Name:        name,
			VRAM:        vram,
			GPULayers:   layers,
			Description: fmt.Sprintf("%s — %d MB VRAM — ROCm acceleration", name, vram),
		}, true
	}
	return GPUInfo{}, false
}

func detectAMDSysfs() (GPUInfo, bool) {
	if runtime.GOOS != "linux" {
		return GPUInfo{}, false
	}

	// Try lspci first (more portable across containers/environments)
	if info, ok := detectAMDLspci(); ok {
		return info, true
	}

	// Fallback: /sys/class/drm
	vendor, err := readSysfsFile("/sys/class/drm/*/device/vendor")
	if err != nil || vendor != "0x1002" {
		return GPUInfo{}, false
	}

	deviceID, err := readSysfsFile("/sys/class/drm/*/device/device")
	if err != nil {
		return GPUInfo{}, false
	}

	// Read VRAM via sysfs — pure Go, no bash dependency.
	vram := 0
	sysfsVRAM, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	for _, match := range sysfsVRAM {
		if data, err := os.ReadFile(match); err == nil {
			if v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil && v > 0 {
				vram = int(v / (1024 * 1024)) // bytes → MB
				break
			}
		}
	}

	// Read VRAM via sysfs — pure Go, no bash dependency.
	sysfsMatches, _ := filepath.Glob("/sys/class/drm/card*/device/mem_info_vram_total")
	for _, match := range sysfsMatches {
		if data, err := os.ReadFile(match); err == nil {
			if v, err := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err == nil && v > 0 {
				vram = int(v / (1024 * 1024)) // bytes → MB
				break
			}
		}
	}

	layers := recommendLayers(vram)
	logx.Printf("GPU detected: AMD device %s via sysfs (VRAM: %d MB, recommending %d layers)", deviceID, vram, layers)

	return GPUInfo{
		Type:        GPUTypeAMD,
		Name:        fmt.Sprintf("AMD GPU (device %s)", deviceID),
		VRAM:        vram,
		GPULayers:   layers,
		Description: fmt.Sprintf("AMD GPU (device %s) — %d MB VRAM — ROCm recommended", deviceID, vram),
	}, true
}

// ─── Apple Silicon (Metal) Detection ──────────────────────────────

func detectAppleSilicon() (GPUInfo, bool) {
	if runtime.GOOS != "darwin" {
		return GPUInfo{}, false
	}

	// Check for Apple Silicon via sysctl
	out, err := exec.Command("sysctl", "-n", "hw.optional.arm64").Output()
	if err != nil || strings.TrimSpace(string(out)) != "1" {
		logx.Printf("GPU: not Apple Silicon (sysctl hw.optional.arm64: %v)", err)
		return GPUInfo{}, false
	}

	// Get chip name (e.g. "Apple M3 Pro")
	chipOut, err := exec.Command("sysctl", "-n", "machdep.cpu.brand_string").Output()
	chipName := "Apple Silicon"
	if err == nil {
		if c := strings.TrimSpace(string(chipOut)); c != "" {
			chipName = c
		}
	}

	// Get total unified memory in MB
	ramOut, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
	ramMB := 0
	if err == nil {
		if v, parseErr := strconv.ParseInt(strings.TrimSpace(string(ramOut)), 10, 64); parseErr == nil {
			ramMB = int(v / (1024 * 1024))
		}
	}

	// Apple Silicon uses unified memory — offload all layers
	// Models up to ~30B params fit comfortably in 16GB+ unified memory.
	logx.Printf("GPU detected: %s (%d MB unified memory — Metal acceleration)", chipName, ramMB)

	return GPUInfo{
		Type:        GPUTypeMetal,
		Name:        chipName,
		VRAM:        ramMB,
		GPULayers:   999,
		Description: fmt.Sprintf("%s — %d MB Unified Memory — Metal acceleration", chipName, ramMB),
	}, true
}

// ─── Layer Recommendation ────────────────────────────────────────

// autoGPULayers picks n_gpu_layers for an "auto" request (the caller passed
// gpuLayers < 0). recommendLayers alone only buckets by total VRAM and never
// returns "offload everything" below 24 GB — so a 4B model on an 8 GB card
// was capped at 33 layers when all of them plus the KV cache would fit with
// room to spare, needlessly splitting it onto the CPU and tanking tok/s.
//
// When the model file itself comfortably fits in VRAM (weights + headroom
// for the KV cache, compute buffers and fragmentation), offload everything;
// otherwise fall back to the VRAM bucket. Deliberately conservative: a wrong
// "fits" guess makes llama-server OOM at load, a wrong "doesn't fit" only
// costs some speed — so the headroom margin is generous and any uncertainty
// (no VRAM figure, unreadable model file) falls back to the bucket.
//
// ctxSize is the context window the model starts with: a long one takes more
// memory than the flat allowance for it below.
func autoGPULayers(modelPath string, gpu GPUInfo, ctxSize int) int {
	bucket := gpu.GPULayers
	if gpu.VRAM <= 0 {
		return bucket
	}
	m := readModelMemory(modelPath)
	if m.sizeMB <= 0 {
		return bucket
	}
	if gpu.Type == GPUTypeMetal {
		// Apple's figure is the whole computer's memory, not a card's own: only
		// a share of it is the graphics side's to use (see metalMemoryShare).
		usable := float64(gpu.VRAM) * metalMemoryShare
		if m.neededMB(ctxSize) <= usable {
			return 999
		}
		return recommendLayers(int(usable))
	}
	// weights ×1.25 (KV cache + compute/context buffers + allocator slack)
	// plus a flat 1 GB floor so tiny models on tiny cards still keep a real
	// margin.
	needed := math.Max(m.sizeMB*1.25+1024, m.neededMB(ctxSize))
	if needed < float64(gpu.VRAM) {
		return 999
	}
	if gpu.VRAM < minDedicatedVRAMMB {
		// The figure of integrated graphics is the slice of main memory reserved
		// for them. A few layers there cost speed (measured on an APU: 10.5 tokens
		// a second with 8 layers, 13 with none).
		return 0
	}
	return bucket
}

// recommendLayers estimates the optimal n_gpu_layers based on VRAM.
// Uses float division so that e.g. 6143 MB (≈6 GB) hits the ≥6 GB bucket
// instead of being truncated to 5 GB by integer division.
func recommendLayers(vramMB int) int {
	if vramMB <= 0 {
		return 0
	}

	vramGB := float64(vramMB) / 1024.0

	switch {
	case vramGB >= 24: // RTX 3090/4090, A5000
		return 999 // Offload everything
	case vramGB >= 16: // RTX 4080, A4000
		return 80
	case vramGB >= 12: // RTX 3060 12GB, RTX 4070
		return 48
	case vramGB >= 8: // RTX 3060 8GB, RTX 4060
		return 33
	case vramGB >= 6: // GTX 1660, RTX 2060
		return 20
	case vramGB >= 4:
		return 12
	default:
		return 8
	}
}
