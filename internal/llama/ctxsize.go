package llama

import (
	"math"
	"os"
	"strconv"
	"strings"

	"memo/internal/gguf"
	"memo/internal/logx"
)

// The context window of a model nobody chose one for.
//
// Every model used to start with 4096 tokens, whatever it can do and whatever
// the computer has, so Memo forgot the start of a conversation after a few
// messages. The window costs memory, though (a 4B model takes about 150 KB for
// every token), and a model that does not fit does not start at all. So the
// default is the largest step the model supports that fits in the memory that is
// free right now.

// contextSteps are the windows offered automatically, largest first.
var contextSteps = []int{32768, 16384, 12288, 8192, 4096}

const (
	// engineOverheadMB is what llama-server needs besides the weights and the
	// conversation: compute buffers and the process itself.
	engineOverheadMB = 768
	// minDedicatedVRAMMB separates a real graphics card from the small slice of
	// main memory an integrated one reports as its own.
	minDedicatedVRAMMB = 2048
	// metalMemoryShare is the part of an Apple computer's shared memory that is
	// the graphics side's to use; macOS itself draws the line at about two thirds.
	metalMemoryShare = 0.67
)

// modelMemory is what decides whether a model fits.
type modelMemory struct {
	maxContext int     // the model's own limit, 0 = unknown
	sizeMB     float64 // weights
	kvPerToken int64   // bytes of conversation memory per token
}

func readModelMemory(modelPath string) modelMemory {
	var m modelMemory
	if fi, err := os.Stat(modelPath); err == nil {
		m.sizeMB = float64(fi.Size()) / (1024 * 1024)
	}
	if meta, err := gguf.Read(modelPath); err == nil {
		m.maxContext, m.kvPerToken = meta.ContextLength, meta.KVBytesPerToken
	}
	if m.kvPerToken <= 0 {
		// The file does not say: about 60 bytes per MB of a 4-bit model.
		m.kvPerToken = int64(m.sizeMB * 60)
	}
	return m
}

// neededMB is the memory the model takes with a window of ctx tokens.
func (m modelMemory) neededMB(ctx int) float64 {
	return m.sizeMB*1.05 + float64(m.kvPerToken)*float64(ctx)/(1024*1024) + engineOverheadMB
}

// largestContext returns the largest step the model supports that fits in
// budgetMB, 0 when not even the smallest does. The top step needs room to spare:
// it is a comfort, not worth crowding out everything else on the computer.
func (m modelMemory) largestContext(budgetMB float64) int {
	for i, step := range contextSteps {
		ctx := step
		if m.maxContext > 0 && ctx > m.maxContext {
			if i < len(contextSteps)-1 {
				continue
			}
			ctx = m.maxContext // a model below the smallest step gets all it has
		}
		need := m.neededMB(ctx)
		if i == 0 {
			need *= 2
		}
		if need <= budgetMB {
			return ctx
		}
	}
	return 0
}

// defaultContext picks the window for m on a computer with gpu and freeMB of
// free main memory (0 = unknown).
func defaultContext(m modelMemory, gpu GPUInfo, freeMB int) int {
	free := float64(freeMB)
	if free <= 0 {
		free = float64(gpu.RAMTotalMb) / 2
	}
	switch {
	case gpu.Type == GPUTypeMetal && gpu.VRAM > 0:
		if free <= 0 {
			free = float64(gpu.VRAM) / 2
		}
		free = math.Min(free, float64(gpu.VRAM)*metalMemoryShare)
	case gpu.Type != GPUTypeCPU && gpu.VRAM >= minDedicatedVRAMMB:
		// Entirely on the card is by far the fastest: keep it there as long as
		// that leaves a usable window, and share with main memory otherwise.
		if ctx := m.largestContext(float64(gpu.VRAM)); ctx >= 8192 || (ctx > 0 && ctx == m.maxContext) {
			return ctx
		}
		free += float64(gpu.VRAM) * 0.8
	}
	if ctx := m.largestContext(free); ctx > 0 {
		return ctx
	}
	// Too little memory even for the smallest step (or no figures at all): still
	// try, the engine says it when the model really does not fit.
	smallest := contextSteps[len(contextSteps)-1]
	if m.maxContext > 0 && m.maxContext < smallest {
		return m.maxContext
	}
	return smallest
}

// defaultContextFor is defaultContext for a model file on this computer.
func defaultContextFor(modelPath string, gpu GPUInfo) int {
	free := availableRAMMb()
	ctx := defaultContext(readModelMemory(modelPath), gpu, free)
	logx.Printf("llama: no context size chosen, using %d (free memory %d MB)", ctx, free)
	return ctx
}

// parseVMStat turns the output of macOS' `vm_stat` into MB that a new program can
// use: free pages plus the ones holding files that can be dropped.
func parseVMStat(out string) int {
	pageSize, pages := 4096, 0
	for _, line := range strings.Split(out, "\n") {
		if _, rest, ok := strings.Cut(line, "page size of "); ok {
			if fields := strings.Fields(rest); len(fields) > 0 {
				if n, err := strconv.Atoi(fields[0]); err == nil && n > 0 {
					pageSize = n
				}
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch strings.TrimSpace(name) {
		case "Pages free", "Pages inactive", "Pages speculative", "Pages purgeable":
			if n, err := strconv.Atoi(strings.Trim(value, " .")); err == nil {
				pages += n
			}
		}
	}
	return int(int64(pages) * int64(pageSize) / (1024 * 1024))
}
