// SPDX-License-Identifier: AGPL-3.0-or-later

package mcpserver

import _ "embed"

// AgentSkill is the "using Memo" skill (PLAN_mcp_server.md §10.7) that
// `memo mcp install` writes into an agent's global skills folder. It lives
// here, next to the tools it describes, and is embedded in the binary so
// the installed copy always matches the backend's tools; skill_test.go
// fails if it names a tool this build does not have.
//
//go:embed skill/SKILL.md
var AgentSkill string
