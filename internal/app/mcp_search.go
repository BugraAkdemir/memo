// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"memo/internal/logx"
	"memo/internal/mcpserver"
	"memo/internal/memory"
)

// errMCPMemoryNotReady is what an agent reads while the store is still
// opening. An empty result here would say "the user has no such memory".
var errMCPMemoryNotReady = errors.New("Memo's memory is not ready yet; try again in a few seconds")

// mcpSearch is one memory_search call. It is deliberately not
// retrieveMemory: that one builds a chat prompt, so it puts the pinned facts
// first whatever was asked. An agent that searches wants what matches; the
// facts have their own tool (memory_known_facts).
type mcpSearch struct {
	a     *App
	query string
	limit int
	// lexicalOnly is set once the embedding model turned out to be down, so
	// a search over many projects does not wait for the same outage in each.
	lexicalOnly bool
}

// in searches one pool: saved facts and past conversations together, best
// match first.
func (s *mcpSearch) in(ctx context.Context, sc memory.Scope) ([]memory.MemoryResult, error) {
	s.a.cfgMu.RLock()
	minSimilarity := s.a.cfg.Memory.MinSimilarity
	s.a.cfgMu.RUnlock()

	s.a.storeMu.RLock()
	defer s.a.storeMu.RUnlock()
	if s.a.store == nil {
		return nil, errMCPMemoryNotReady
	}
	// Fetch more than asked for: the ranking below may lift results the
	// store had placed further down, and near-duplicates are dropped.
	fetch := s.limit * 2
	if !s.lexicalOnly {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		rs, err := s.a.store.RetrieveContext(rctx, sc, s.query, fetch, minSimilarity)
		cancel()
		if err == nil {
			return rankMCPSearch(rs, s.limit), nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		logx.Printf("MCP: memory search without embeddings: %v", err)
		s.lexicalOnly = true
	}
	lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rs, err := s.a.store.RetrieveLexicalContext(lctx, sc, s.query, fetch)
	if err != nil {
		return nil, fmt.Errorf("searching the memory: %w", err)
	}
	return rankMCPSearch(rs, s.limit), nil
}

// rankMCPSearch orders hits by how well they match alone. RetrieveContext
// also multiplies the score by an importance weight (0.8 + 0.1 per level),
// which is right for a prompt but lets a dozen loosely related saved facts
// (importance 5) push the one matching conversation (importance 3) out of
// the list; that weight is taken out again here. Keyword-only results carry
// no score at all and keep the store's order.
func rankMCPSearch(rs []memory.MemoryResult, limit int) []memory.MemoryResult {
	ranked := slices.Clone(rs)
	for i := range ranked {
		importance := min(max(ranked[i].Importance, 1), 5)
		ranked[i].Similarity /= float32(0.8 + float64(importance)*0.1)
	}
	slices.SortStableFunc(ranked, func(x, y memory.MemoryResult) int { return cmp.Compare(y.Similarity, x.Similarity) })
	out := make([]memory.MemoryResult, 0, min(len(ranked), limit))
	for _, r := range ranked {
		if len(out) == limit {
			break
		}
		if !slices.ContainsFunc(out, func(kept memory.MemoryResult) bool {
			return memory.NearDuplicateContent(kept.Content, r.Content)
		}) {
			out = append(out, r)
		}
	}
	return out
}

// mcpMemoryKind and mcpMemoryMatch say in words what a search hit is and
// why it was found.
func mcpMemoryKind(r memory.MemoryResult) string {
	switch r.Source {
	case "explicit":
		return mcpserver.MemoryKindFact
	case "mail":
		return mcpserver.MemoryKindMail
	}
	return mcpserver.MemoryKindConversation
}

func mcpMemoryMatch(r memory.MemoryResult) string {
	switch r.MatchType {
	case "vector":
		return "meaning"
	case "fts":
		return "words"
	case "hybrid":
		return "words and meaning"
	}
	return ""
}
