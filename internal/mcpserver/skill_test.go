// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import (
	"regexp"
	"strings"
	"testing"
)

// Every backticked snake_case name in the skill must be a tool some group
// grants — so the skill never teaches an agent a tool that does not exist
// (a rename here without the skill fails this test).
func TestAgentSkill_NamesOnlyRealTools(t *testing.T) {
	if !strings.HasPrefix(AgentSkill, "---\nname: memo\ndescription: ") {
		t.Fatalf("skill frontmatter missing or wrong:\n%s", AgentSkill[:min(len(AgentSkill), 120)])
	}
	known := map[string]bool{}
	for _, g := range KnownGroups() {
		for _, name := range groupTools[g] {
			known[name] = true
		}
	}
	for _, name := range alwaysTools {
		known[name] = true
	}
	re := regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)`")
	seen := 0
	for _, m := range re.FindAllStringSubmatch(AgentSkill, -1) {
		seen++
		if !known[m[1]] {
			t.Errorf("skill mentions %q, which no MCP group provides", m[1])
		}
	}
	if seen < 10 {
		t.Fatalf("only %d tool names found; the check is not looking at the skill", seen)
	}
}
