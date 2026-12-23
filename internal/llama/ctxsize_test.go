package llama

import "testing"

// qwen4B is what a recommended 4B model in 4 bits really looks like: 2.4 GB and
// 144 KB of conversation memory per token.
var qwen4B = modelMemory{maxContext: 40960, sizeMB: 2382, kvPerToken: 147456}

func TestDefaultContext(t *testing.T) {
	cpu := func(ramMB int) GPUInfo { return GPUInfo{Type: GPUTypeCPU, RAMTotalMb: ramMB} }
	cases := []struct {
		name   string
		model  modelMemory
		gpu    GPUInfo
		freeMB int
		want   int
	}{
		{"32 GB computer", qwen4B, cpu(32768), 26000, 32768},
		{"16 GB computer", qwen4B, cpu(16384), 9000, 16384},
		{"8 GB computer", qwen4B, cpu(8192), 4600, 8192},
		{"8 GB computer, much of it in use", qwen4B, cpu(8192), 3900, 4096},
		{"hardly any memory: try the smallest", qwen4B, cpu(8192), 1000, 4096},
		{"free memory unknown: half of all of it", qwen4B, cpu(16384), 0, 16384},
		{"nothing known", qwen4B, GPUInfo{}, 0, 4096},
		{"the model's own limit", modelMemory{maxContext: 2048, sizeMB: 600, kvPerToken: 40000}, cpu(16384), 9000, 2048},
		{"8 GB graphics card holds all of it", qwen4B, GPUInfo{Type: GPUTypeNVIDIA, VRAM: 8192}, 9000, 16384},
		{"integrated graphics count as main memory", qwen4B, GPUInfo{Type: GPUTypeAMD, VRAM: 512}, 9000, 16384},
		{"8 GB Mac", qwen4B, GPUInfo{Type: GPUTypeMetal, VRAM: 8192}, 5000, 12288},
	}
	for _, tc := range cases {
		if got := defaultContext(tc.model, tc.gpu, tc.freeMB); got != tc.want {
			t.Errorf("%s: defaultContext = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestParseVMStat(t *testing.T) {
	const out = "Mach Virtual Memory Statistics: (page size of 16384 bytes)\n" +
		"Pages free:                               10000.\n" +
		"Pages active:                            200000.\n" +
		"Pages inactive:                           40000.\n" +
		"Pages speculative:                         5000.\n" +
		"Pages purgeable:                           1400.\n" +
		"File-backed pages:                        90000.\n"
	// (10000 + 40000 + 5000 + 1400) pages of 16 KB.
	if got, want := parseVMStat(out), 881; got != want {
		t.Errorf("parseVMStat = %d, want %d", got, want)
	}
	if got := parseVMStat(""); got != 0 {
		t.Errorf("parseVMStat(\"\") = %d, want 0", got)
	}
}
