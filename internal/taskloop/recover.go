package taskloop

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"memo/internal/logx"
	"memo/internal/truncate"
)

// This file is about lists that stopped: why they did, and how a person gets
// the unfinished part going again.

var (
	// ErrAlreadyRunning: the list is being worked on right now.
	ErrAlreadyRunning = errors.New("task list is already running")
	// ErrNothingToRetry: no item of the list failed.
	ErrNothingToRetry = errors.New("task list has no failed items")
)

// userError is a sentence for a person that code can still tell apart.
type userError struct {
	text string
	kind error
}

func (e *userError) Error() string { return e.text }
func (e *userError) Unwrap() error { return e.kind }

func (e *Engine) runningError() error {
	return &userError{text: e.txt("Bu liste zaten çalışıyor.", "This list is already running."), kind: ErrAlreadyRunning}
}

func (e *Engine) cancelledError() error {
	return errors.New(e.txt("Bu liste iptal edildi; devam ettirilemez.", "This list was cancelled; it cannot be continued."))
}

func (e *Engine) skippedNote() string {
	return e.txt("sen atladın", "you skipped it")
}

// itemResultMax keeps an item's result readable in a list (in characters).
const itemResultMax = 600

// Finished reports whether a list with this status has come to its end.
func Finished(status string) bool {
	switch status {
	case taskListDone, taskListFailed, taskListCancelled:
		return true
	}
	return false
}

// setNote records why a list stopped ("" = it is going again).
func (e *Engine) setNote(listID, note string) {
	if err := e.store.SetNote(listID, note); err != nil {
		logx.Printf("TASKLOOP: set note %s: %v", listID, err)
	}
}

// RetryFailed puts the items of a list that got stuck back in line and starts
// it; finished items stay finished. A list that failed before its first item
// (the plan could not be made) is simply started again.
func (e *Engine) RetryFailed(ctx context.Context, listID string) error {
	tl, err := e.store.Get(listID)
	if err != nil {
		return err
	}
	if e.IsRunning(listID) {
		return e.runningError()
	}
	if tl.Status == taskListCancelled {
		return e.cancelledError()
	}
	stuck := false
	for _, it := range tl.Items {
		stuck = stuck || it.Status == "stuck"
	}
	if !stuck && tl.Status != taskListFailed {
		return &userError{
			text: e.txt("Bu listede yeniden denenecek bir madde yok.", "No item of this list needs another try."),
			kind: ErrNothingToRetry,
		}
	}
	e.retry.Cancel(listID)
	e.clearTransientFor(listID)
	if stuck {
		if e.store.HasPlan(listID) {
			if err := e.store.ResetStuckSteps(listID); err != nil {
				return err
			}
		}
		if err := e.store.ResetStuckItems(listID); err != nil {
			return err
		}
	}
	return e.Start(ctx, listID)
}

// unfinishedReason says which step kept an item from being finished, and why.
func (e *Engine) unfinishedReason(plan *Plan, itemID string) string {
	waiting := ""
	for _, s := range plan.StepsForItem(itemID) {
		if s.Status == "stuck" {
			why := truncateLine(s.Note, 300)
			if why == "" {
				why = e.txt("sebep belirtilmedi", "no reason was given")
			}
			return fmt.Sprintf(e.txt("%s adımı bitmedi (%s): %s", "Step %s did not finish (%s): %s"), s.ID, truncateLine(s.Text, 80), why)
		}
		if s.Status != "done" && waiting == "" {
			waiting = s.ID
		}
	}
	if waiting != "" {
		return fmt.Sprintf(e.txt("%s adımı başlayamadı: gerek duyduğu bir adım bitmedi", "Step %s could not start: a step it needs did not finish"), waiting)
	}
	return e.txt("bazı adımlar tamamlanamadı", "some steps could not be finished")
}

// stepsResult is what a planned item did: one line for each of its steps.
func stepsResult(steps []PlanStep) string {
	lines := make([]string, 0, len(steps))
	for _, s := range steps {
		line := s.Result
		if line == "" {
			line = truncateLine(s.Text, 140)
		}
		lines = append(lines, s.ID+" — "+line)
	}
	return truncate.Text(strings.Join(lines, "\n"), itemResultMax)
}
