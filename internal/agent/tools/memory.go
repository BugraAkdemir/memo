// SPDX-License-Identifier: AGPL-3.0-or-later

package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Memories backs the remember_fact and forget_memory agent tools. Set by App
// after initialization, like Skills.
var Memories interface {
	// RememberFact saves text in the memory the turn's chat reads.
	RememberFact(ctx context.Context, text string) (string, error)
	// AskToForget looks for what is meant and returns the numbered list the
	// person has to choose from. It never deletes: the person's answer does.
	AskToForget(ctx context.Context, what string) (string, error)
}

// RememberFact is remember_fact's ExecuteFn.
func RememberFact(ctx context.Context, argsJSON json.RawMessage, _ string, _ func(string) error) (string, error) {
	var args struct {
		Fact string `json:"fact"`
	}
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.Fact) == "" {
		return "", fmt.Errorf("fact is empty")
	}
	if Memories == nil || !MemoryAllowed(ctx) {
		return "", fmt.Errorf("memory is not available here; nothing was saved")
	}
	return Memories.RememberFact(ctx, strings.TrimSpace(args.Fact))
}

// ForgetMemory is forget_memory's ExecuteFn.
func ForgetMemory(ctx context.Context, argsJSON json.RawMessage, _ string, _ func(string) error) (string, error) {
	var args struct {
		What string `json:"what"`
	}
	if err := json.Unmarshal(argsJSON, &args); err != nil {
		return "", fmt.Errorf("invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.What) == "" {
		return "", fmt.Errorf("say what to forget")
	}
	if Memories == nil || !MemoryAllowed(ctx) {
		return "", fmt.Errorf("memory is not available here; nothing was deleted")
	}
	return Memories.AskToForget(ctx, args.What)
}

type memoryAccessKey struct{}

// WithMemoryAccess marks whether the account behind an HTTP request may use
// memory, so that asking the model is no way around the permission.
func WithMemoryAccess(ctx context.Context, allowed bool) context.Context {
	return context.WithValue(ctx, memoryAccessKey{}, allowed)
}

// MemoryAllowed is true for callers that never went through HTTP.
func MemoryAllowed(ctx context.Context) bool {
	allowed, known := ctx.Value(memoryAccessKey{}).(bool)
	return !known || allowed
}
