package taskloop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestClassifyProviderErr(t *testing.T) {
	cases := []struct {
		msg  string
		want providerFailKind
	}{
		{"provider rate limited", failRateLimited},
		{"status 429: Too Many Requests", failRateLimited},
		{"Error 429 (Resource has been exhausted (e.g. check quota))", failRateLimited},
		{"the model is overloaded, please try again", failRateLimited},
		{"authentication error (status 401): invalid x-api-key", failAuth},
		{"status 403: permission denied", failAuth},
		{"invalid API key provided", failAuth},
		{"model not found: gpt-9", failAuth},
		{"status 503: service unavailable", failTransient},
		{"context deadline exceeded", failTransient},
		{"dial tcp: connection refused", failTransient},
		// Permanent config faults bucket with auth (park, don't timer-retry) even
		// when they carry a 5xx/4xx status that would otherwise read as transient.
		{`API Error: 502 model must be "type/model-id", got "claude-code"`, failAuth},
		{`{"type":"error","status":400,"error":{"type":"invalid_request_error","message":"The 'codex' model is not supported when using Codex with a ChatGPT account."}}`, failAuth},
		{"400 Bad Request: unknown model", failAuth},
		{"some unrelated parsing failure", failOther},
		{"", failOther},
		// Agent-internal failures must NOT be treated as provider problems —
		// otherwise self-heal loops on a tool-permission timeout.
		{"işçi hatası: ⚠️ Agent execution cancelled (permission timeout)", failOther},
		{"AGENT [write_file] ERROR: Permission wait cancelled", failOther},
		{"tool call rejected by user", failOther},
		{"reached iteration limit (40)", failOther},
	}
	for _, c := range cases {
		var err error
		if c.msg != "" {
			err = errors.New(c.msg)
		}
		if got := classifyProviderErr(err); got != c.want {
			t.Errorf("classifyProviderErr(%q) = %d, want %d", c.msg, got, c.want)
		}
	}
}

func TestErrHelpers(t *testing.T) {
	if !IsRateLimitErr(errors.New("HTTP 429 quota exceeded")) {
		t.Error("IsRateLimitErr missed a 429")
	}
	if !IsAuthErr(errors.New("401 unauthorized")) {
		t.Error("IsAuthErr missed a 401")
	}
	if !IsTransientErr(errors.New("502 bad gateway")) {
		t.Error("IsTransientErr missed a 502")
	}
	if IsRateLimitErr(errors.New("401 unauthorized")) {
		t.Error("IsRateLimitErr false positive on a 401")
	}
}

func TestRetryAfterHint(t *testing.T) {
	cases := map[string]int{
		"Rate limited. Please try again in 34 seconds.": 34,
		"retry after 120s": 120,
		"Retry-After: 5":   5,
		"no hint here":     0,
		"":                 0,
	}
	for msg, want := range cases {
		var err error
		if msg != "" {
			err = errors.New(msg)
		}
		if got := retryAfterHint(err); got != want {
			t.Errorf("retryAfterHint(%q) = %d, want %d", msg, got, want)
		}
	}
}

// A provider that the list names and that cannot be used ends the list wherever
// that is noticed: no second try, no waiting for it, no other item. What was being
// done goes back in line, so that the list can be started again.
func TestEngine_UnusableProviderEndsTheList(t *testing.T) {
	gone := &ProviderUnusableError{Text: `"home" is switched off (rate limit, dial tcp).`}
	plan := Plan{Steps: []PlanStep{
		{ID: "S1", ItemID: "1", Text: "a"},
		{ID: "S2", ItemID: "2", Text: "b", DependsOn: []string{"S1"}},
	}}
	for _, where := range []string{"planner", "step", "check", "escalation", "pending escalation", "worker", "review"} {
		t.Run(where, func(t *testing.T) {
			var calls atomic.Int32
			fails := func(here string) error {
				if here != where {
					return nil
				}
				calls.Add(1)
				return fmt.Errorf("%s: %w", here, gone)
			}
			var events []string
			var mu sync.Mutex
			store, _ := NewStore(t.TempDir())
			tl, _ := store.Create("c1", "T", []string{"item a", "item b"})
			if where != "worker" && where != "review" {
				_ = store.SetMode(tl.ID, ModePlanner)
			}
			offline := where == "pending escalation"
			eng := NewEngine(store,
				func(context.Context, string, string) (string, error) { return "ok", fails("worker") },
				func(context.Context, string, string) (bool, string, error) { return true, "", fails("review") },
				func(bool) {},
				func(name, data string) {
					mu.Lock()
					defer mu.Unlock()
					if name == "tasklist:finished" {
						events = append(events, data)
					}
				},
				WithAutoApprovePlan(true), WithMaxExecutorAttempts(1),
				WithPlanner(func(_ context.Context, listID, _, _, _ string, _ []string, _ string) (*Plan, error) {
					p := plan
					p.ListID = listID
					return &p, fails("planner")
				}),
				WithStepRunner(func(context.Context, string, PlanStep, string) (string, error) {
					if strings.HasSuffix(where, "escalation") {
						return "", errors.New("the step does not work")
					}
					return "did it", fails("step")
				}),
				WithAcceptanceChecker(func(context.Context, string, PlanStep) (bool, string, error) { return true, "", fails("check") }),
				WithEscalator(func(context.Context, string, PlanStep, EscalationInput) ([]PlanStep, error) {
					if offline {
						return nil, errors.New("dial tcp: no such host")
					}
					calls.Add(1)
					return nil, fmt.Errorf("planner: %w", gone)
				}),
			)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			defer eng.Shutdown(ctx)
			if err := eng.Start(ctx, tl.ID); err != nil {
				t.Fatal(err)
			}
			if offline {
				waitForStatus(t, store, tl.ID, taskListWaitingEscalation, 5*time.Second)
				eng.Stop(tl.ID)
				waitUntilStopped(t, eng, tl.ID)
				offline = false
				if err := eng.Start(ctx, tl.ID); err != nil {
					t.Fatal(err)
				}
			}
			waitForStatus(t, store, tl.ID, taskListFailed, 5*time.Second)
			waitUntilStopped(t, eng, tl.ID)

			got, _ := store.Get(tl.ID)
			if got.Note != gone.Text {
				t.Errorf("note = %q", got.Note)
			}
			if n := calls.Load(); n != 1 {
				t.Errorf("asked %d times, want once", n)
			}
			mu.Lock()
			if len(events) != 1 || events[0] != tl.ID+":"+taskListFailed {
				t.Errorf("finished events = %v", events)
			}
			mu.Unlock()
			for _, it := range got.Items {
				if it.Status != "pending" {
					t.Errorf("item %q = %s, want pending", it.Text, it.Status)
				}
			}
			if where == "step" || where == "check" {
				saved, err := store.GetPlan(tl.ID)
				if err != nil {
					t.Fatal(err)
				}
				if s := saved.Steps[0]; s.Status != "pending" || s.Attempts != 0 {
					t.Errorf("step = %+v, want it back in line with all its tries", s)
				}
			}
		})
	}
}

// Wherever a list waits or gives up, the person reads the sentence that came with
// the failure. The raw text still decides what the list does, and they do not see it.
func TestEngine_SaysWhyInWords(t *testing.T) {
	const said = "The provider does not answer. Try again."
	for _, tc := range []struct{ name, where, raw, status string }{
		{"unknown", "worker", "something odd", taskListFailed},
		{"outage, waiting", "worker", "status 503", taskListWaitingLimit},
		{"outage, given up", "worker", "status 503", taskListFailed},
		{"limit", "worker", "status 429", taskListWaitingLimit},
		{"wrong key", "worker", "status 401", taskListWaitingUser},
		{"writing sub-agent", string(SubRoleCoder), "something odd", taskListFailed},
		{"writing sub-agent, a sentence", string(SubRoleCoder), "", taskListFailed},
		{"reading sub-agent", string(SubRoleReviewer), "something odd", taskListFailed},
		{"review", "review", "something odd", taskListFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var failed error = &ExplainedError{Err: errors.New(tc.raw + " RAW"), Text: said}
			if tc.raw == "" {
				failed = errors.New(said)
			}
			var mu sync.Mutex
			var shown []string
			store, _ := NewStore(t.TempDir())
			item := "an item"
			if tc.where == string(SubRoleCoder) || tc.where == string(SubRoleReviewer) {
				item += " [parallel]"
			}
			tl, _ := store.Create("c1", "T", []string{item})
			delay := time.Hour
			if tc.name == "outage, given up" {
				delay = time.Millisecond
			}
			eng := NewEngine(store,
				func(context.Context, string, string) (string, error) {
					if tc.where == "worker" {
						return "", failed
					}
					return "ok", nil
				},
				func(context.Context, string, string) (bool, string, error) { return false, "", failed },
				func(bool) {},
				func(name, data string) {
					mu.Lock()
					defer mu.Unlock()
					shown = append(shown, name+" "+data)
				},
				WithText(english),
				WithRetryScheduler(time.Hour), WithTransientRetryDelays(delay),
				WithSubAgents(NewSubAgentOrchestrator(workerRegressionRunner(func(context.Context, SubAgentSpec, bool) (string, error) {
					return "", failed
				}), 1), func(context.Context, string, string) []SubAgentSpec { return specsFor(SubRole(tc.where)) }),
			)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			defer eng.Shutdown(ctx)
			if err := eng.Start(ctx, tl.ID); err != nil {
				t.Fatal(err)
			}
			waitForStatus(t, store, tl.ID, tc.status, 5*time.Second)
			waitUntilStopped(t, eng, tl.ID)

			got, _ := store.Get(tl.ID)
			if note := got.Note + got.Items[0].Note; !strings.Contains(note, said) {
				t.Errorf("list %q, item %q: want the sentence", got.Note, got.Items[0].Note)
			}
			mu.Lock()
			defer mu.Unlock()
			all := strings.Join(append(shown, got.Note, got.Items[0].Note), "\n")
			if strings.Contains(all, "RAW") || strings.Contains(all, "coder sub-agent") || strings.Count(all, said) < 2 && tc.name != "limit" {
				t.Errorf("events and notes, want the sentence in both and no raw text:\n%s", all)
			}
		})
	}
}

func waitUntilStopped(t *testing.T, eng *Engine, listID string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); eng.IsRunning(listID); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the list still runs")
		}
	}
}
