// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"cmp"
	"path/filepath"
	"slices"

	"memo/internal/mcpserver"
	"memo/internal/memory"
	"memo/internal/project"
)

// Per-pool caps for memory scope "all": the current project gets the full
// limit, everything else a few results each, so one call stays small and
// the current project is never crowded out by a busier one.
const (
	mcpOtherPoolLimit = 3
	mcpMaxOtherPools  = 8
)

// searchPools runs fetch once per memory pool — the current project, the
// general pool, then every other set-up Memo project — and labels each
// result with its pool. Pools are searched one by one instead of through
// memory.AllProjects because a result does not say which project it came
// from, and telling them apart is the whole point of scope "all".
//
// Memory of a project that is no longer registered (folder deleted or
// moved) is not reachable here; Memo's own memory screens still show it.
func (b mcpBackend) searchPools(acc mcpserver.MemoryAccess, limit int, fetch func(memory.Scope) ([]memory.MemoryResult, error)) ([]mcpserver.MemoryItem, error) {
	type pool struct {
		scope memory.Scope
		label mcpserver.PoolLabel
		limit int
	}
	registered := b.a.projectManager().Registered()
	slices.SortFunc(registered, func(x, y project.Resolved) int { return cmp.Compare(x.Root, y.Root) })

	var pools []pool
	generalLimit := limit
	if acc.ProjectID != "" {
		name := filepath.Base(acc.ProjectRoot)
		for _, p := range registered {
			if p.ID == acc.ProjectID {
				name = projectDisplayName(p)
			}
		}
		pools = append(pools, pool{memory.ProjectScope(acc.ProjectID), mcpserver.PoolLabel{Kind: mcpserver.PoolCurrent, Name: name, Root: acc.ProjectRoot}, limit})
		generalLimit = max(mcpOtherPoolLimit, limit/2)
	}
	pools = append(pools, pool{memory.ProjectScope(""), mcpserver.PoolLabel{Kind: mcpserver.PoolGeneral}, generalLimit})
	others := 0
	for _, p := range registered {
		if p.ID == acc.ProjectID || others == mcpMaxOtherPools {
			continue
		}
		others++
		pools = append(pools, pool{memory.ProjectScope(p.ID), mcpserver.PoolLabel{Kind: mcpserver.PoolOther, Name: projectDisplayName(p), Root: p.Root}, mcpOtherPoolLimit})
	}

	var out []mcpserver.MemoryItem
	for _, p := range pools {
		rs, err := fetch(p.scope)
		if err != nil {
			return nil, err
		}
		for _, it := range toMCPItems(rs, p.limit) {
			it.Pool = p.label
			out = append(out, it)
		}
	}
	return out, nil
}

func projectDisplayName(p project.Resolved) string {
	if p.Info != nil && p.Info.Name != "" {
		return p.Info.Name
	}
	return filepath.Base(p.Root)
}
