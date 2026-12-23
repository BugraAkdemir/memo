// SPDX-License-Identifier: AGPL-3.0-or-later

package app

import (
	"cmp"
	"path/filepath"
	"slices"
	"strings"

	"memo/internal/mcpserver"
	"memo/internal/memory"
	"memo/internal/memory/mdmirror"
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
	related := b.relatedProjects(acc.ProjectID, registered)
	// Related projects first: when only some fit, they are the useful ones.
	slices.SortStableFunc(registered, func(x, y project.Resolved) int {
		return cmp.Compare(boolRank(!related[x.ID]), boolRank(!related[y.ID]))
	})
	others := 0
	for _, p := range registered {
		if p.ID == acc.ProjectID || others == mcpMaxOtherPools {
			continue
		}
		others++
		pools = append(pools, pool{memory.ProjectScope(p.ID), mcpserver.PoolLabel{Kind: mcpserver.PoolOther, Name: projectDisplayName(p), Root: p.Root, Related: related[p.ID]}, mcpOtherPoolLimit})
	}

	var out []mcpserver.MemoryItem
	for i, p := range pools {
		rs, err := fetch(p.scope)
		if err != nil {
			return nil, err
		}
		for _, it := range toMCPItems(rs, p.limit) {
			it.Pool = p.label
			if i > 0 {
				it.ID = "" // only the first pool can be changed from here
			}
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

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// relatedProjects are the projects the user linked with the current one in
// the memory notes: listed in its hub's related list, or listing it in
// theirs.
func (b mcpBackend) relatedProjects(current string, registered []project.Resolved) map[string]bool {
	out := map[string]bool{}
	if current == "" {
		return out
	}
	byName := map[string]string{}
	var curName string
	for _, p := range registered {
		byName[strings.ToLower(projectDisplayName(p))] = p.ID
		if p.ID == current {
			curName = projectDisplayName(p)
		}
	}
	for _, p := range registered {
		pool := mdmirror.Pool{ProjectID: p.ID, Name: projectDisplayName(p), Dir: ProjectMemoryNotesDir(p.Root)}
		for _, name := range mdmirror.Related(pool) {
			switch {
			case p.ID == current:
				if id, ok := byName[strings.ToLower(name)]; ok && id != current {
					out[id] = true
				}
			case strings.EqualFold(name, curName):
				out[p.ID] = true
			}
		}
	}
	return out
}
