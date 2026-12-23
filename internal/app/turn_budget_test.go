package app

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestTurnBudget_WaitingForThePersonDoesNotCount(t *testing.T) {
	ctx, pause, cancel := withTurnBudget(context.Background(), 300*time.Millisecond)
	defer cancel()
	pause(true)
	select {
	case <-ctx.Done():
		t.Fatal("the turn ended while it waited for an answer")
	case <-time.After(700 * time.Millisecond):
	}
	pause(false)
	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), errTurnBudget) {
			t.Errorf("cause = %v, want errTurnBudget", context.Cause(ctx))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the time limit no longer works after a pause")
	}
}
