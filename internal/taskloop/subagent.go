package taskloop

import (
	"context"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"

	"memo/internal/logx"
	"memo/internal/truncate"
)

// SubRole is the part a sub-agent plays for one large task item.
type SubRole string

const (
	SubRoleCoder    SubRole = "coder"       // the ONLY sub-agent allowed to write files
	SubRoleAnalyzer SubRole = "analyzer"    // read-only: understand the code / the ask
	SubRoleReviewer SubRole = "reviewer"    // read-only: critique the coder's output
	SubRoleTester   SubRole = "test-runner" // read-only: run the allowlisted test commands
)

// SubAgentSpec is one sub-agent to run for an item.
type SubAgentSpec struct {
	Role         SubRole
	Model        string
	Local        bool // the role is set to the model on this computer
	SystemPrompt string
	Task         string
}

// SubAgentResult is one sub-agent's outcome. Err is per-spec: one failing
// reader sibling does not cancel the others. A failed coder stops the batch.
type SubAgentResult struct {
	Role   SubRole
	Output string
	Err    error
}

// SubAgentRunner executes a single sub-agent turn. writeCapable selects the
// full (coder) vs read-only registry on the host side.
type SubAgentRunner interface {
	Run(ctx context.Context, spec SubAgentSpec, writeCapable bool) (string, error)
}

// SubAgentOrchestrator fans an item out to one writer + parallel readers.
type SubAgentOrchestrator struct {
	runner SubAgentRunner
	maxPar int
}

func NewSubAgentOrchestrator(runner SubAgentRunner, maxPar int) *SubAgentOrchestrator {
	if maxPar < 1 {
		maxPar = 3
	}
	return &SubAgentOrchestrator{runner: runner, maxPar: maxPar}
}

// Spawn runs the specs in two phases so single-writer is race-free by
// construction: phase 1 runs the lone coder (if any) to completion, phase 2
// fans the read-only roles out in parallel (capped at maxPar). More than one
// coder spec is a programming error and returns an error immediately.
func (o *SubAgentOrchestrator) Spawn(ctx context.Context, itemText string, specs []SubAgentSpec) ([]SubAgentResult, error) {
	coders := 0
	for _, s := range specs {
		if s.Role == SubRoleCoder {
			coders++
		}
	}
	if coders > 1 {
		return nil, fmt.Errorf("taskloop: %d coder sub-agents requested; exactly one may write", coders)
	}

	results := make([]SubAgentResult, len(specs))
	for i, spec := range specs {
		results[i].Role = spec.Role
	}
	if err := ctx.Err(); err != nil {
		return results, err
	}
	var coderHandoff string

	// Phase 1: the writer, alone.
	for i, s := range specs {
		if s.Role != SubRoleCoder {
			continue
		}
		out, err := o.runner.Run(ctx, s, true)
		results[i] = SubAgentResult{Role: s.Role, Output: out, Err: err}
		logx.Printf("TASKLOOP: sub-agent coder done (err=%v)", err)
		if err != nil {
			return results, fmt.Errorf("coder sub-agent: %w", err)
		}
		coderHandoff = truncate.Text(out, 4000)
	}

	if err := ctx.Err(); err != nil {
		return results, err
	}

	// Phase 2: read-only roles in parallel. Give each fresh reader the coder's
	// bounded handoff so it can verify the actual work without rediscovering it.
	sem := make(chan struct{}, o.maxPar)
	var wg sync.WaitGroup
	for i, s := range specs {
		if s.Role == SubRoleCoder {
			continue
		}
		if coderHandoff != "" {
			s.Task += "\n\n--- Coder output (verify this work) ---\n" + coderHandoff
		}
		wg.Add(1)
		go func(i int, s SubAgentSpec) {
			defer wg.Done()
			// A panic anywhere inside o.runner.Run (provider response
			// parsing, tool execution, ...) used to have nothing between
			// it and the top of the goroutine stack — Go's default
			// behavior for an unrecovered panic in ANY goroutine is to
			// crash the entire process, taking down every concurrently
			// active chat/WhatsApp/Telegram session with it, not just this
			// task. Same class of bug BUG_REPORT.md's P0-2 found (and
			// fixed twice) in Live Mode's tool-call goroutines. Recovered
			// here instead of via logx.GoRecover so the panic also lands
			// in this spec's own result as a normal per-spec error — one
			// sub-agent panicking still shouldn't cancel its siblings,
			// matching SubAgentResult's existing "one failing sibling does
			// not cancel the others" contract.
			defer func() {
				if r := recover(); r != nil {
					logx.Printf("PANIC in taskloop.SubAgentOrchestrator.Spawn (role=%s): %v\n%s", s.Role, r, string(debug.Stack()))
					results[i] = SubAgentResult{Role: s.Role, Err: fmt.Errorf("sub-agent %s panicked: %v", s.Role, r)}
				}
			}()
			select {
			case <-ctx.Done():
				results[i].Err = ctx.Err()
				return
			case sem <- struct{}{}:
			}
			defer func() { <-sem }()
			if err := ctx.Err(); err != nil {
				results[i].Err = err
				return
			}
			out, err := o.runner.Run(ctx, s, false)
			results[i] = SubAgentResult{Role: s.Role, Output: out, Err: err}
			logx.Printf("TASKLOOP: sub-agent %s done (err=%v)", s.Role, err)
		}(i, s)
	}
	wg.Wait()

	return results, ctx.Err()
}

// AggregateResults folds sub-agent outputs into one string for the chief
// review, tagging each section by role and noting failures inline.
func AggregateResults(results []SubAgentResult) string {
	var b strings.Builder
	for _, r := range results {
		fmt.Fprintf(&b, "--- %s ---\n", r.Role)
		if r.Err != nil {
			fmt.Fprintf(&b, "(failed: %v)\n\n", r.Err)
			continue
		}
		b.WriteString(strings.TrimSpace(r.Output))
		b.WriteString("\n\n")
	}
	return strings.TrimSpace(b.String())
}

// shouldSpawn selects explicit fan-out or structurally multi-action items.
// Verbosity alone does not justify paying for four separate model turns.
func shouldSpawn(itemText string) bool {
	t := strings.ToLower(itemText)
	if strings.Contains(t, "[parallel]") {
		return true
	}
	joiners := strings.Count(t, " ve ") + strings.Count(t, " and ") + strings.Count(t, ";")
	bullets := strings.Count(itemText, "\n- ") + strings.Count(itemText, "\n* ")
	return joiners >= 2 || bullets >= 2
}
