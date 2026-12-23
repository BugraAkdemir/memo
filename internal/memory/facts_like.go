// SPDX-License-Identifier: AGPL-3.0-or-later

package memory

import (
	"context"
	"slices"
	"sort"
	"strings"

	"memo/internal/logx"
	"memo/internal/memory/memcmd"
)

// likeMinCosine is how close in meaning a fact must be to be offered when no
// word of the request is in any fact.
const likeMinCosine = 0.6

// FindFactsLike lists the saved facts a person may mean with text ("my old
// address"), for "forget …" in an ordinary sentence: those that share the most
// words with it, whatever their endings, or, when none shares any, those that
// mean nearly the same. It deletes nothing; the person chooses.
func (s *Store) FindFactsLike(ctx context.Context, sc Scope, text string, limit int) ([]MemoryResult, error) {
	facts, err := s.pinnedRows(ctx, sc)
	if err != nil || len(facts) == 0 {
		return nil, err
	}
	need := memcmd.ContentWords(text)
	var out []MemoryResult
	best := 1
	for _, f := range facts {
		have := memcmd.Words(f.r.Content)
		n := 0
		for _, w := range need {
			if slices.ContainsFunc(have, func(x string) bool { return memcmd.SameWord(w, x) }) {
				n++
			}
		}
		if n > best {
			best, out = n, nil
		}
		if n == best {
			out = append(out, f.r)
		}
	}
	if len(out) == 0 && strings.TrimSpace(text) != "" {
		if out, err = s.factsCloseTo(ctx, facts, text); err != nil {
			logx.Printf("MEMORY: looking for facts by meaning: %v", err)
			out = nil
		}
	}
	return out[:min(len(out), limit)], nil
}

func (s *Store) factsCloseTo(ctx context.Context, facts []pinnedRow, text string) ([]MemoryResult, error) {
	emb, err := s.embedChecked(ctx, text)
	if err != nil {
		return nil, err
	}
	norm := vectorNorm(emb)
	var out []MemoryResult
	for _, f := range facts {
		f.r.Similarity = cosineSimilarityFast(emb, norm, f.vec, vectorNorm(f.vec))
		if f.r.Similarity >= likeMinCosine {
			out = append(out, f.r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Similarity > out[j].Similarity })
	return out[:min(len(out), 3)], nil
}
