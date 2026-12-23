package llama

import (
	"errors"
	"strings"
	"time"
)

// StartReason is why a model did not start, as a fixed code a caller can turn
// into a sentence for the person.
type StartReason string

const (
	ReasonEngineMissing    StartReason = "engine_missing"    // no llama-server on this computer
	ReasonPermission       StartReason = "permission"        // the engine file may not be run
	ReasonLibraryMissing   StartReason = "library_missing"   // the engine needs a library the system lacks
	ReasonOutOfMemory      StartReason = "out_of_memory"     // RAM or VRAM
	ReasonModelDamaged     StartReason = "model_damaged"     // incomplete or corrupt file
	ReasonModelUnsupported StartReason = "model_unsupported" // the engine does not know this model
	ReasonTimeout          StartReason = "timeout"           // still loading when the time was up
	ReasonCrashed          StartReason = "crashed"           // closed without a reason Memo recognizes
)

// StartupError says why the engine did not come up with a model.
type StartupError struct {
	Reason StartReason
	text   string
	cause  error
}

func (e *StartupError) Error() string {
	if e.cause != nil {
		return "llama: " + e.text + ": " + e.cause.Error()
	}
	return "llama: " + e.text
}

func (e *StartupError) Unwrap() error { return e.cause }

// ReasonOf returns why err happened, ReasonCrashed when it does not say.
func ReasonOf(err error) StartReason {
	var se *StartupError
	if errors.As(err, &se) {
		return se.Reason
	}
	if err != nil && strings.Contains(strings.ToLower(err.Error()), "permission denied") {
		return ReasonPermission
	}
	return ReasonCrashed
}

// startupFailure explains an engine that closed while loading, from what it
// wrote to its log and from how it ended (exit is ClassifyExit's code).
func startupFailure(logTail, exit string) *StartupError {
	reason := classifyStartupLog(logTail)
	if reason == ReasonCrashed && exit == "oom_killed" {
		reason = ReasonOutOfMemory
	}
	detail := map[StartReason]string{
		ReasonOutOfMemory:      ": out of memory",
		ReasonModelDamaged:     ": the model file is incomplete or damaged",
		ReasonModelUnsupported: ": the engine does not know this model",
		ReasonLibraryMissing:   ": a shared library is missing",
	}[reason]
	return &StartupError{Reason: reason, text: "server process exited during startup" + detail}
}

// classifyStartupLog names the reason llama-server gives in its own log. The
// order matters: a file that cannot be read also ends in "failed to load model",
// and a missing library ends everything before the model is even looked at.
func classifyStartupLog(logTail string) StartReason {
	t := strings.ToLower(logTail)
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(t, s) {
				return true
			}
		}
		return false
	}
	switch {
	case has("error while loading shared libraries", "cannot open shared object", "library not loaded",
		"symbol lookup error", "undefined symbol", "version `glibc", "version `glibcxx"):
		return ReasonLibraryMissing
	case has("unknown model architecture", "unsupported model architecture", "unknown pre-tokenizer type"):
		return ReasonModelUnsupported
	case has("invalid magic", "bad magic", "corrupted or incomplete", "not within the file bounds",
		"failed to read magic", "failed to read key-value", "failed to read tensor", "wrong number of tensors",
		"failed to load model from file: unexpectedly reached end of file"):
		return ReasonModelDamaged
	case has("out of memory", "not enough memory", "cannot allocate memory", "insufficient memory",
		"failed to allocate", "unable to allocate", "outofdevicememory", "outofhostmemory", "bad_alloc", "out of vram"):
		return ReasonOutOfMemory
	}
	return ReasonCrashed
}

// startTimeout is the error of a model that is still loading when time is up.
func startTimeout(after time.Duration) *StartupError {
	return &StartupError{Reason: ReasonTimeout, text: "server failed to become ready within " + after.String()}
}
