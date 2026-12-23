package llama

import (
	"errors"
	"os"
	"testing"
	"time"
)

func TestClassifyStartupLog(t *testing.T) {
	cases := []struct {
		name string
		log  string
		want StartReason
	}{
		{"new architecture", "llama_model_load: error loading model: error loading model architecture: unknown model architecture: 'qwen9'", ReasonModelUnsupported},
		{"half a download", "llama_model_load: error loading model: tensor 'blk.30.ffn_up.weight' data is not within the file bounds, model is corrupted or incomplete", ReasonModelDamaged},
		{"not a model", "gguf_init_from_file_impl: invalid magic characters: '<!DO', expected 'GGUF'", ReasonModelDamaged},
		{"library", "llama-server: error while loading shared libraries: libgomp.so.1: cannot open shared object file: No such file or directory", ReasonLibraryMissing},
		{"mac library", "dyld[812]: Library not loaded: @rpath/libllama.dylib", ReasonLibraryMissing},
		{"main memory", "ggml_backend_cpu_buffer_type_alloc_buffer: failed to allocate buffer of size 9001752960", ReasonOutOfMemory},
		{"graphics memory", "vk::Device::allocateMemory: ErrorOutOfDeviceMemory", ReasonOutOfMemory},
		{"nothing known", "main: exiting due to model loading error", ReasonCrashed},
		{"no output", "", ReasonCrashed},
	}
	for _, tc := range cases {
		if got := classifyStartupLog(tc.log); got != tc.want {
			t.Errorf("%s: classifyStartupLog = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestStartupFailure_KilledBySystemMeansMemory(t *testing.T) {
	if got := startupFailure("loading model", "oom_killed").Reason; got != ReasonOutOfMemory {
		t.Errorf("reason = %q, want %q", got, ReasonOutOfMemory)
	}
	// What the log says wins over how the process ended.
	if got := startupFailure("unknown model architecture: 'x'", "oom_killed").Reason; got != ReasonModelUnsupported {
		t.Errorf("reason = %q, want %q", got, ReasonModelUnsupported)
	}
}

// The anonymous summary classifies the error text; the typed errors must land on
// the codes it has always used.
func TestStartupErrors_KeepTheirSummaryCodes(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{startupFailure("", ""), "crash_at_load"},
		{startupFailure("bad_alloc", ""), "oom"},
		{startupFailure("unknown model architecture", ""), "crash_at_load"},
		{startTimeout(3 * time.Minute), "timeout"},
		{&StartupError{Reason: ReasonEngineMissing, text: "engine not found"}, "missing_file"},
	}
	for _, tc := range cases {
		if got := ClassifyStartError(tc.err); got != tc.want {
			t.Errorf("ClassifyStartError(%q) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

func TestReasonOf(t *testing.T) {
	if got := ReasonOf(&os.PathError{Op: "fork/exec", Path: "/x/llama-server", Err: os.ErrPermission}); got != ReasonPermission {
		t.Errorf("ReasonOf(permission) = %q, want %q", got, ReasonPermission)
	}
	if got := ReasonOf(errors.New("something else")); got != ReasonCrashed {
		t.Errorf("ReasonOf(unknown) = %q, want %q", got, ReasonCrashed)
	}
}
